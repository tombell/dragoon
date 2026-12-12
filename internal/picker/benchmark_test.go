package picker

import (
	"fmt"
	"testing"

	"github.com/tombell/dragoon/internal/search"
)

func BenchmarkFilter(b *testing.B) {
	for _, n := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("entries=%d", n), func(b *testing.B) {
			m := model{rows: make([]search.Result, n)}
			for i := range m.rows {
				m.rows[i].Path = fmt.Sprintf("/home/dev/Work/team-%d/Project-%05d", i%10, i)
			}
			// Reuse the index slice like a keystroke after the first draw.
			m.apply()
			m.filter = "team-3 project"
			b.ReportAllocs()
			for b.Loop() {
				m.apply()
			}
			if len(m.visible) != n/10 {
				b.Fatalf("got %d matches, want %d", len(m.visible), n/10)
			}
		})
	}
}
