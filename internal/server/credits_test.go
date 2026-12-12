package server

import (
	"testing"
	"time"
)

func seg(a, b float64) [2]time.Duration {
	return [2]time.Duration{
		time.Duration(a * float64(time.Second)),
		time.Duration(b * float64(time.Second)),
	}
}

func TestCreditsRunStart(t *testing.T) {
	runtime := 3043 * time.Second // Medici S03E01's shape
	cases := []struct {
		name  string
		segs  [][2]time.Duration
		want  time.Duration
		found bool
	}{
		{
			// Tonight's measured Medici tail (pic_th 0.90
			// merges the text cards): one run to the end.
			name:  "one run to the end",
			segs:  [][2]time.Duration{seg(2946, 3043)},
			want:  2946 * time.Second,
			found: true,
		},
		{
			// Fragmented by bright text cards: gaps under
			// 4 s merge into the one run.
			name: "fragmented run merges",
			segs: [][2]time.Duration{
				seg(2946, 2952), seg(2955, 2976), seg(2979, 3043),
			},
			want:  2946 * time.Second,
			found: true,
		},
		{
			// A 10 s bright gap (a real scene) splits the
			// run: only the later part is the credits.
			name: "bright gap splits",
			segs: [][2]time.Duration{
				seg(2900, 2910), seg(2920, 3043),
			},
			want:  2920 * time.Second,
			found: true,
		},
		{
			// A post-credits scene: the last black segment
			// does not reach the end — no credits point.
			name:  "stinger means no point",
			segs:  [][2]time.Duration{seg(2946, 3010)},
			want:  0,
			found: false,
		},
		{
			// A closing fade alone is not a credits roll.
			name:  "short fade is not credits",
			segs:  [][2]time.Duration{seg(3038, 3043)},
			want:  0,
			found: false,
		},
		{
			name:  "no segments",
			segs:  nil,
			want:  0,
			found: false,
		},
	}
	for _, c := range cases {
		got, found := creditsRunStart(c.segs, runtime)
		if found != c.found || got != c.want {
			t.Errorf("%s: got (%v, %v), want (%v, %v)", c.name, got, found, c.want, c.found)
		}
	}
}
