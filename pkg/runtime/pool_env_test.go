package runtime

import (
	goruntime "runtime"
	"testing"
)

func TestDefaultPoolSizeEnv(t *testing.T) {
	t.Run("GOMPHER_NUM_THREADS takes precedence", func(t *testing.T) {
		t.Setenv("GOMPHER_NUM_THREADS", "6")
		t.Setenv("OMP_NUM_THREADS", "3")
		if got := defaultPoolSize(); got != 6 {
			t.Fatalf("got %d, want 6", got)
		}
	})

	t.Run("falls back to OMP_NUM_THREADS", func(t *testing.T) {
		t.Setenv("GOMPHER_NUM_THREADS", "")
		t.Setenv("OMP_NUM_THREADS", "5")
		if got := defaultPoolSize(); got != 5 {
			t.Fatalf("got %d, want 5", got)
		}
	})

	t.Run("ignores invalid or non-positive values", func(t *testing.T) {
		t.Setenv("GOMPHER_NUM_THREADS", "abc")
		t.Setenv("OMP_NUM_THREADS", "-2")
		want := normalizedPoolSize(goruntime.GOMAXPROCS(0))
		if got := defaultPoolSize(); got != want {
			t.Fatalf("got %d, want %d", got, want)
		}
	})
}
