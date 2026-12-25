package main

// Basic Naiad does not compare texts itself. This is here so that modules can share it.

// edits pairs up the equal parts of two lists. Lists too large to compare count as wholly changed.
func edits(a, b []string, emit func(op byte, s []string)) {
	x := 0
	for x < len(a) && x < len(b) && a[x] == b[x] {
		x++
	}
	y := 0
	for y < len(a)-x && y < len(b)-x && a[len(a)-1-y] == b[len(b)-1-y] {
		y++
	}
	put := func(op byte, s []string) {
		if len(s) > 0 {
			emit(op, s)
		}
	}
	put('=', a[:x])
	m, n := a[x:len(a)-y], b[x:len(b)-y]
	if len(m)*len(n) > 9_000_000 {
		put('-', m)
		put('+', n)
	} else {
		w := len(n) + 1
		l := make([]int32, (len(m)+1)*w)
		for i := len(m) - 1; i >= 0; i-- {
			for j := len(n) - 1; j >= 0; j-- {
				if m[i] == n[j] {
					l[i*w+j] = l[(i+1)*w+j+1] + 1
				} else {
					l[i*w+j] = max(l[(i+1)*w+j], l[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(m) || j < len(n) {
			i0, j0 := i, j
			for i < len(m) && j < len(n) && m[i] == n[j] {
				i, j = i+1, j+1
			}
			put('=', m[i0:i])
			i0, j0 = i, j
			for i < len(m) && (j == len(n) || m[i] != n[j] && l[(i+1)*w+j] >= l[i*w+j+1]) {
				i++
			}
			put('-', m[i0:i])
			for j < len(n) && (i == len(m) || m[i] != n[j] && l[(i+1)*w+j] < l[i*w+j+1]) {
				j++
			}
			put('+', n[j0:j])
		}
	}
	put('=', a[len(a)-y:])
}
