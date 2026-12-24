package web

import "strings"

// line is one line of a comparison: Op is '+', '-', ' ', or '…' for a run of
// unchanged lines that is not shown.
type line struct {
	Op   string
	Text string
}

const context3 = 3 // unchanged lines shown around a change

func diff(a, b string) []line {
	x, y := strings.Split(strings.TrimRight(a, "\n"), "\n"), strings.Split(strings.TrimRight(b, "\n"), "\n")
	var head, tail []string
	for len(x) > 0 && len(y) > 0 && x[0] == y[0] {
		head, x, y = append(head, x[0]), x[1:], y[1:]
	}
	for len(x) > 0 && len(y) > 0 && x[len(x)-1] == y[len(y)-1] {
		tail, x, y = append(tail, x[len(x)-1]), x[:len(x)-1], y[:len(y)-1]
	}
	var out []line
	for _, l := range head {
		out = append(out, line{" ", l})
	}
	out = append(out, middle(x, y)...)
	for i := len(tail) - 1; i >= 0; i-- {
		out = append(out, line{" ", tail[i]})
	}
	return fold(out)
}

func middle(x, y []string) []line {
	var out []line
	i, j := 0, 0
	// Longest common subsequence, unless the table would be too large; then the
	// old block is shown as replaced by the new one.
	if len(x)*len(y) <= 4_000_000 {
		w := len(y) + 1
		t := make([]int32, (len(x)+1)*w)
		for i := len(x) - 1; i >= 0; i-- {
			for j := len(y) - 1; j >= 0; j-- {
				if x[i] == y[j] {
					t[i*w+j] = t[(i+1)*w+j+1] + 1
				} else {
					t[i*w+j] = max(t[(i+1)*w+j], t[i*w+j+1])
				}
			}
		}
		for i < len(x) && j < len(y) {
			switch {
			case x[i] == y[j]:
				out = append(out, line{" ", x[i]})
				i, j = i+1, j+1
			case t[(i+1)*w+j] >= t[i*w+j+1]:
				out = append(out, line{"-", x[i]})
				i++
			default:
				out = append(out, line{"+", y[j]})
				j++
			}
		}
	}
	for ; i < len(x); i++ {
		out = append(out, line{"-", x[i]})
	}
	for ; j < len(y); j++ {
		out = append(out, line{"+", y[j]})
	}
	return out
}

func fold(all []line) []line {
	show := make([]bool, len(all))
	for i, l := range all {
		if l.Op != " " {
			for k := max(0, i-context3); k <= min(len(all)-1, i+context3); k++ {
				show[k] = true
			}
		}
	}
	var out []line
	for i, l := range all {
		if show[i] {
			out = append(out, l)
		} else if i == 0 || show[i-1] {
			out = append(out, line{Op: "…"})
		}
	}
	return out
}
