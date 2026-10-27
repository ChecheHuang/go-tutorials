package main

import "testing"

// TS: bench.add("+= 串接", () => concatPlus(1000))（tinybench）。差別：Go 內建在 go test 裡，名字以 Benchmark 開頭即可
func BenchmarkConcatPlus(b *testing.B) {
	// TS: tinybench 用 time / iterations 選項決定跑多久；Go 的 b.N 由框架自動加大到結果穩定，不要自己改
	for i := 0; i < b.N; i++ {
		ConcatPlus(1000)
	}
}

func BenchmarkConcatBuilder(b *testing.B) {
	for i := 0; i < b.N; i++ {
		ConcatBuilder(1000)
	}
}

func BenchmarkSliceAppend(b *testing.B) {
	for i := 0; i < b.N; i++ {
		SliceAppend(10000)
	}
}

// TS: JS 的 benchmark 工具不會回報「每次分配幾次記憶體」；Go 加 -benchmem 就有 B/op、allocs/op，這組最能看出預分配的差別
func BenchmarkSlicePrealloc(b *testing.B) {
	for i := 0; i < b.N; i++ {
		SlicePrealloc(10000)
	}
}
