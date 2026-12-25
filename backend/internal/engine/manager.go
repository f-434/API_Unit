package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"

	"apiunit/internal/model"
	"apiunit/internal/protocol"
	"apiunit/internal/store"
	"apiunit/internal/tokens"
)

type Module interface {
	Kind() model.RunKind
	Title() string
	Validate(raw json.RawMessage) (any, error)
	Run(ctx context.Context, sess *Session, cfg any) error
	Summary(sess *Session) model.RunSummary
}

type Manager struct {
	mu       sync.Mutex
	store    *store.Store
	client   *protocol.Client
	counter  *tokens.Counter
	maxRuns  int
	modules  map[model.RunKind]Module
	sessions map[string]*Session
	active   int
}

func NewManager(st *store.Store, client *protocol.Client, counter *tokens.Counter, maxRuns int) *Manager {
	if maxRuns < 1 {
		maxRuns = 1
	}
	return &Manager{
		store:    st,
		client:   client,
		counter:  counter,
		maxRuns:  maxRuns,
		modules:  map[model.RunKind]Module{},
		sessions: map[string]*Session{},
	}
}

func (m *Manager) Register(mod Module) { m.modules[mod.Kind()] = mod }

// Title 返回已注册模块的展示名称；未知类型返回空字符串。
func (m *Manager) Title(kind model.RunKind) string {
	if mod, ok := m.modules[kind]; ok {
		return mod.Title()
	}
	return ""
}

// Module 返回已注册模块，便于可选能力（如定时任务默认配置）按接口探测。
func (m *Manager) Module(kind model.RunKind) Module {
	return m.modules[kind]
}

// ValidateConfig 只校验模块配置，不创建运行；用于保存定时任务前提前发现非法参数。
func (m *Manager) ValidateConfig(kind model.RunKind, raw json.RawMessage) error {
	mod, ok := m.modules[kind]
	if !ok {
		return fmt.Errorf("未知测试类型: %s", kind)
	}
	_, err := mod.Validate(raw)
	return err
}

// ScheduleConfigProvider 是模块可选实现的定时任务默认配置生成能力。
// 新模块实现该接口后即可被定时任务自动调用，无需修改调度器。
type ScheduleConfigProvider interface {
	BuildScheduleConfig(st *store.Store, targetID string, models []string) (json.RawMessage, error)
}

func (m *Manager) Kinds() []map[string]string {
	out := make([]map[string]string, 0, len(m.modules))
	for _, mod := range m.modules {
		out = append(out, map[string]string{"kind": string(mod.Kind()), "title": mod.Title()})
	}
	// map 遍历顺序不稳定，按 kind 排序保证前端菜单/复选框顺序固定。
	sort.Slice(out, func(i, j int) bool { return out[i]["kind"] < out[j]["kind"] })
	return out
}

func (m *Manager) Counter() *tokens.Counter { return m.counter }
func (m *Manager) Store() *store.Store      { return m.store }

func (m *Manager) Start(kind model.RunKind, raw json.RawMessage) (*model.Run, error) {
	return m.startRun(kind, raw, model.RunMeta{}, "")
}

// StartWithMeta 与 Start 相同，但追加来源/批次元数据，便于测试历史分组。
func (m *Manager) StartWithMeta(kind model.RunKind, raw json.RawMessage, meta model.RunMeta) (*model.Run, error) {
	return m.startRun(kind, raw, meta, "")
}

// StartExisting 启动一条已经预先创建的 queued 运行记录（快速开始按批次
// 预先创建全部项目，整批同时启动，不排队等待并发额度）。
func (m *Manager) StartExisting(kind model.RunKind, raw json.RawMessage, runID string) (*model.Run, error) {
	return m.startRun(kind, raw, model.RunMeta{}, runID)
}

func (m *Manager) startRun(kind model.RunKind, raw json.RawMessage, meta model.RunMeta, existingRunID string) (*model.Run, error) {
	mod, ok := m.modules[kind]
	if !ok {
		return nil, fmt.Errorf("未知测试类型: %s", kind)
	}
	cfg, err := mod.Validate(raw)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	// 快速开始批次已经统一创建并允许整批同步启动，不受单人并发额度排队限制。
	if existingRunID == "" && m.active >= m.maxRuns {
		m.mu.Unlock()
		return nil, fmt.Errorf("当前已有 %d 个测试在运行，请等待结束或先停止", m.active)
	}
	m.active++
	m.mu.Unlock()
	releaseActive := func() {
		m.mu.Lock()
		m.active--
		m.mu.Unlock()
	}

	var run *model.Run
	if existingRunID != "" {
		run, err = m.store.GetRun(existingRunID)
		if err != nil {
			releaseActive()
			return nil, err
		}
		if run.Kind != kind {
			releaseActive()
			return nil, fmt.Errorf("测试类型不匹配")
		}
		if run.Status != model.StatusQueued {
			releaseActive()
			return nil, fmt.Errorf("测试状态不是排队中")
		}
	} else {
		runID := model.NewID("r_")
		run = &model.Run{
			ID: runID, Kind: kind, Status: model.StatusQueued, Config: string(raw),
			Source: meta.Source, BatchID: meta.BatchID, BatchName: meta.BatchName,
		}
		if err := m.store.CreateRun(run); err != nil {
			releaseActive()
			return nil, err
		}
	}
	prices, _ := m.store.ListPrices()
	sess := NewSession(run.ID, kind, m.store, m.client, m.counter, prices)
	sess.StartPumps()

	m.mu.Lock()
	m.sessions[run.ID] = sess
	m.mu.Unlock()

	go m.execute(mod, sess, cfg)
	return run, nil
}

func (m *Manager) execute(mod Module, sess *Session, cfg any) {
	status := model.StatusCompleted
	errMsg := ""

	defer func() {
		sess.cancel()
		if r := recover(); r != nil {
			status = model.StatusFailed
			errMsg = fmt.Sprintf("测试内部错误: %v", r)
			log.Printf("run %s panic: %v", sess.RunID, r)
		}
		if v := sess.persistErr.Load(); v != nil && errMsg == "" {
			errMsg = "部分结果持久化失败: " + v.(string)
		}
		sess.live.setStatus(string(status))
		if errMsg != "" {
			sess.live.setError(errMsg)
		}
		var summary model.RunSummary
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("run %s summary panic: %v", sess.RunID, r)
					summary = sess.Headline()
				}
			}()
			summary = mod.Summary(sess)
		}()
		base := sess.Headline()
		if summary.Total == 0 && base.Total > 0 {
			summary.Total = base.Total
			summary.Success = base.Success
			summary.Failed = base.Failed
			summary.Canceled = base.Canceled
			summary.SuccessRate = base.SuccessRate
			summary.QPS = base.QPS
			summary.RPM = base.RPM
			summary.ElapsedMs = base.ElapsedMs
			summary.Cost = base.Cost
			summary.Planned = base.Planned
			summary.Models = base.Models
			summary.Targets = base.Targets
		}
		if summary.ElapsedMs == 0 {
			summary.ElapsedMs = base.ElapsedMs
		}
		// Persist the terminal run before broadcasting "done" over SSE so a
		// client that reacts to the event cannot observe a stale running row.
		if err := m.store.FinishRun(sess.RunID, status, summary, errMsg); err != nil {
			log.Printf("finish run %s: %v", sess.RunID, err)
		}
		sess.FinishSession(status, errMsg)
		m.mu.Lock()
		delete(m.sessions, sess.RunID)
		m.active--
		m.mu.Unlock()
	}()

	if err := m.store.StartRun(sess.RunID); err != nil {
		status = model.StatusFailed
		errMsg = "更新测试状态失败: " + err.Error()
		return
	}
	sess.live.setStatus(string(model.StatusRunning))

	err := mod.Run(sess.ctx, sess, cfg)
	switch {
	case err == nil && sess.StopRequested():
		status = model.StatusStopped
	case err == nil:
		status = model.StatusCompleted
	case sess.StopRequested() || errors.Is(err, context.Canceled):
		status = model.StatusStopped
	default:
		status = model.StatusFailed
		errMsg = err.Error()
	}
}

func (m *Manager) Session(id string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

func (m *Manager) Live(id string) (*model.Live, bool) {
	s := m.Session(id)
	if s == nil {
		return nil, false
	}
	return s.LiveSnapshot(), true
}

func (m *Manager) Stop(id string) bool {
	s := m.Session(id)
	if s == nil {
		return false
	}
	s.Stop()
	return true
}

func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

func (m *Manager) Shutdown() {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	for _, s := range list {
		s.Stop()
	}
}
