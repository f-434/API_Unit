package store

import (
	"testing"

	"apiunit/internal/model"
)

// TestListItemsFiltersByTarget 保证同一模型挂在多个上游时，按上游隔离
// 查询结果，避免智力测试并排预览把不同渠道的场景混在一起。
func TestListItemsFiltersByTarget(t *testing.T) {
	st := newTestStore(t)
	run := &model.Run{ID: "r_test", Kind: model.KindAuthenticity, Status: model.StatusCompleted}
	if err := st.CreateRun(run); err != nil {
		t.Fatal(err)
	}
	items := []model.Item{
		{RunID: run.ID, Index: 0, TargetID: "t1", TargetName: "a", Model: "m", Category: "intelligence", CaseID: "intel.svg.1"},
		{RunID: run.ID, Index: 1, TargetID: "t2", TargetName: "b", Model: "m", Category: "intelligence", CaseID: "intel.svg.1"},
		{RunID: run.ID, Index: 2, TargetID: "t1", TargetName: "a", Model: "m", Category: "intelligence", CaseID: "intel.svg.2"},
	}
	if err := st.InsertItems(items); err != nil {
		t.Fatal(err)
	}
	got, total, err := st.ListItems(ItemFilter{RunID: run.ID, TargetID: "t1", Model: "m", Category: "intelligence"})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(got) != 2 {
		t.Fatalf("total=%d len=%d, want 2/2", total, len(got))
	}
	for _, it := range got {
		if it.TargetID != "t1" {
			t.Fatalf("leaked item from target %s", it.TargetID)
		}
	}
}

// TestStreamItemsAll 验证流式导出逐行读取明细，并正确统计正文体积。
func TestStreamItemsAll(t *testing.T) {
	st := newTestStore(t)
	run := &model.Run{ID: "r_stream", Kind: model.KindStress, Status: model.StatusCompleted}
	if err := st.CreateRun(run); err != nil {
		t.Fatal(err)
	}
	items := []model.Item{
		{RunID: run.ID, Index: 0, Model: "m", OutputText: "abc", RequestJSON: "{}", ResponseJSON: "{}"},
		{RunID: run.ID, Index: 1, Model: "m", OutputText: "hello"},
	}
	if err := st.InsertItems(items); err != nil {
		t.Fatal(err)
	}
	n, err := st.ItemsPayloadBytes(run.ID)
	if err != nil || n < int64(len("abc")+2+2+len("hello")) {
		t.Fatalf("ItemsPayloadBytes = %d, %v", n, err)
	}
	var count int
	var sawHello bool
	if err := st.StreamItemsAll(run.ID, false, func(it model.Item) error {
		count++
		if it.OutputText == "hello" {
			sawHello = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != 2 || !sawHello {
		t.Fatalf("count=%d sawHello=%v", count, sawHello)
	}
	if err := st.StreamItemsAll(run.ID, true, func(it model.Item) error {
		if it.OutputText != "" || it.RequestJSON != "" || it.ResponseJSON != "" {
			t.Error("light 模式不应加载正文")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
