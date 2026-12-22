package authenticity

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"apiunit/internal/model"
)

func TestAuthFailureIsErrorNotFake(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key","type":"authentication_error"}}`))
	}))
	defer srv.Close()

	st, targetID := testStore(t)
	if err := st.SaveTarget(&model.Target{ID: targetID, Name: "mock", BaseURL: srv.URL, Protocol: model.ProtocolOpenAI}, "sk-test"); err != nil {
		t.Fatal(err)
	}
	report := runModule(t, st, targetID)
	r := report.Models[0]
	if r.Verdict != VerdictError {
		t.Fatalf("verdict=%s, want error; checks=%+v", r.Verdict, r.Checks)
	}
}

func TestHostedStrongPassConcludesAuthentic(t *testing.T) {
	r := &modelRun{
		checks: []CheckReport{
			{ID: "H1", Group: GroupHosted, Weight: WeightHard, Status: StatusPass},
			{ID: "H2", Group: GroupHosted, Weight: WeightHard, Status: StatusPass},
			{ID: "H3", Group: GroupHosted, Weight: WeightHard, Status: StatusPass},
		},
		source: SourceReport{Name: "中转网关（上游未知）", Confidence: "medium"},
	}
	verdict, _ := judge(r)
	if verdict != VerdictAuthentic {
		t.Fatalf("verdict=%s, want authentic", verdict)
	}
}
