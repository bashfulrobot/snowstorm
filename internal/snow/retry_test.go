package snow

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/bashfulrobot/snowstorm/internal/gosnowflake"
)

func TestPingWithRetry(t *testing.T) {
	rejected := &gosnowflake.SnowflakeError{Number: errCodeInvalidIDToken}
	other := errors.New("boom")

	tests := []struct {
		name    string
		results []error
		want    error
		calls   int
	}{
		{"success", []error{nil}, nil, 1},
		{"other error is not retried", []error{other}, other, 1},
		{"rejected token is retried", []error{rejected, nil}, nil, 2},
		{"wrapped rejection is retried", []error{fmt.Errorf("x: %w", rejected), nil}, nil, 2},
		{"retries only once", []error{rejected, rejected}, rejected, 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			ping := func(context.Context) error {
				calls++
				return tt.results[calls-1]
			}
			err := pingWithRetry(context.Background(), ping, time.Second)
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if calls != tt.calls {
				t.Errorf("calls = %d, want %d", calls, tt.calls)
			}
		})
	}
}
