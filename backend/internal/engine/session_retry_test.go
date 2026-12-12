package engine

import "testing"

// TestRetryAttemptsClamp 验证重试次数被限制在合理区间，且不会在 +1 时溢出。
func TestRetryAttemptsClamp(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	cases := []struct {
		in   int
		want int
	}{
		{-5, 1},
		{0, 1},
		{3, 4},
		{maxRetryAttempts, maxRetryAttempts + 1},
		{maxRetryAttempts + 1, maxRetryAttempts + 1},
		{maxInt, maxRetryAttempts + 1},
	}
	for _, c := range cases {
		if got := retryAttempts(RetryPolicy{MaxRetries: c.in}); got != c.want {
			t.Errorf("retryAttempts(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}
