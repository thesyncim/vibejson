package canonical_test

import (
	"fmt"

	"github.com/thesyncim/vibejson"
	"github.com/thesyncim/vibejson/x/canonical"
)

func ExampleAppendIndexed() {
	src := []byte(`{"b":1,"a":[true,"\/"]}`)
	var entries [32]vibejson.IndexEntry
	idx, err := vibejson.BuildIndex(src, entries[:])
	if err != nil {
		panic(err)
	}
	var ws canonical.Workspace
	out, err := canonical.AppendIndexed(nil, idx, &ws)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(out))
	// Output: {"a":[true,"/"],"b":1}
}

func ExampleAppendFastASCII() {
	var dst [64]byte
	out, isCanon, ok := canonical.AppendFastASCII(dst[:0], []byte(`{"z":1,"a":2,"a":3}`), 8)
	fmt.Println(string(out), isCanon, ok)
	// Output: {"a":2,"a":3,"z":1} false true
}

func ExampleIndexIsCanonical() {
	var entries [32]vibejson.IndexEntry
	var ws canonical.Workspace
	idx1, _ := vibejson.BuildIndex([]byte(`{"a":1,"b":2}`), entries[:])
	idx2, _ := vibejson.BuildIndex([]byte(`{"b":2,"a":1}`), entries[:])
	fmt.Println(canonical.IndexIsCanonical(idx1, &ws), canonical.IndexIsCanonical(idx2, &ws))
	// Output: true false
}

func ExampleIntValue() {
	for _, s := range []string{"0", "-42", "-0", "1.0"} {
		v, ok := canonical.IntValue([]byte(s))
		fmt.Printf("%s: %d %v\n", s, v, ok)
	}
	// Output:
	// 0: 0 true
	// -42: -42 true
	// -0: 0 false
	// 1.0: 0 false
}

func ExampleAppendZigzagVarint() {
	var buf [10]byte
	enc := canonical.AppendZigzagVarint(buf[:0], -42)
	val, n := canonical.DecodeZigzagVarint(enc)
	fmt.Println(val, n)
	// Output: -42 1
}
