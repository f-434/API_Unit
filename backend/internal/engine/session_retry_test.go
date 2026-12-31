package engine

import "testing"

// TestRetryAttemptsClamp 验证负数按 0 处理，正常值不再截断，且不会在 +1 时溢出。
func TestRetryAttemptsClamp(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	cases := []struct {
		in   int
		want int
	}{
		{-5, 1},
		{0, 1},
		{3, 4},
		{10, 11},
		{1000, 1001},
		{maxInt, maxInt},
	}
	for _, c := range cases {
		if got := retryAttempts(RetryPolicy{MaxRetries: c.in}); got != c.want {
			t.Errorf("retryAttempts(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}
