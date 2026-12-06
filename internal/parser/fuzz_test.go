package parser

import "testing"

func FuzzParse(f *testing.F) {
	seeds := []string{
		"parallel",
		"parallel num_threads(4) if(n > 0) private(x, y) firstprivate(z)",
		"parallel for schedule(dynamic, len(a)/2) reduction(+:sum) reduction(-:diff)",
		"for schedule(guided, (n+1)/2) nowait lastprivate(k)",
		"sections private(a) reduction(max:m) nowait",
		"parallel sections num_threads(2)",
		"single firstprivate(x) nowait",
		"master",
		"barrier",
		"critical",
		"critical(my_lock)",
		"atomic update",
		"atomic read",
		"atomic write",
		"task depend(in: a[i], out: b[i+1], inout: s.field) if(depth < 4)",
		"taskwait",
		"taskgroup",
		"taskloop grainsize(16) nogroup reduction(+:total)",
		"private(,)",
		"critical((bad))",
		"schedule(static, )",
		"unknown_directive foo(bar)",
		"\tparallel\tprivate(a,\tb)",
		"depend(in: \"str)ing\", out: f(1, (2+3)))",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, directive string) {
		src := "package main\n\nfunc f(n int, a, b []int) {\n\t//gompher " + directive + "\n\t{\n\t\t_ = n\n\t}\n}\n"
		// Must never panic or hang on any malformed directive input.
		_, _ = Parse("fuzz.go", src)

		loopSrc := "package main\n\nfunc f(n int, a []int) {\n\t//gompher " + directive + "\n\tfor i := 0; i < n; i++ {\n\t\t_ = i\n\t}\n}\n"
		_, _ = Parse("fuzz_loop.go", loopSrc)
	})
}
