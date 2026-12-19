package solabi

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// words returns the data of the hex words, ignoring spaces and newlines.
func words(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.Join(strings.Fields(s), ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// params returns the inputs of the JSON ABI entry with the given inputs.
func params(t *testing.T, inputs string) []ABIParam {
	t.Helper()
	var p []ABIParam
	if err := json.Unmarshal([]byte(inputs), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDecodeValues(t *testing.T) {
	for name, test := range map[string]struct {
		inputs string
		data   string
		want   string
	}{
		// The examples of the Solidity ABI specification.
		"static and dynamic": {
			`[{"name": "a", "type": "uint256"}, {"name": "b", "type": "uint32[]"}, {"name": "c", "type": "bytes10"}, {"name": "d", "type": "bytes"}]`,
			`0000000000000000000000000000000000000000000000000000000000000123
			0000000000000000000000000000000000000000000000000000000000000080
			3132333435363738393000000000000000000000000000000000000000000000
			00000000000000000000000000000000000000000000000000000000000000e0
			0000000000000000000000000000000000000000000000000000000000000002
			0000000000000000000000000000000000000000000000000000000000000456
			0000000000000000000000000000000000000000000000000000000000000789
			000000000000000000000000000000000000000000000000000000000000000d
			48656c6c6f2c20776f726c642100000000000000000000000000000000000000`,
			`[{"name":"a","type":"uint256","value":291},` +
				`{"name":"b","type":"uint32[]","value":[{"type":"uint32","value":1110},{"type":"uint32","value":1929}]},` +
				`{"name":"c","type":"bytes10","value":"0x31323334353637383930"},` +
				`{"name":"d","type":"bytes","value":"0x48656c6c6f2c20776f726c6421"}]`,
		},
		"nested dynamic arrays": {
			`[{"type": "uint256[][]"}, {"type": "string[]"}]`,
			`0000000000000000000000000000000000000000000000000000000000000040
			0000000000000000000000000000000000000000000000000000000000000140
			0000000000000000000000000000000000000000000000000000000000000002
			0000000000000000000000000000000000000000000000000000000000000040
			00000000000000000000000000000000000000000000000000000000000000a0
			0000000000000000000000000000000000000000000000000000000000000002
			0000000000000000000000000000000000000000000000000000000000000001
			0000000000000000000000000000000000000000000000000000000000000002
			0000000000000000000000000000000000000000000000000000000000000001
			0000000000000000000000000000000000000000000000000000000000000003
			0000000000000000000000000000000000000000000000000000000000000003
			0000000000000000000000000000000000000000000000000000000000000060
			00000000000000000000000000000000000000000000000000000000000000a0
			00000000000000000000000000000000000000000000000000000000000000e0
			0000000000000000000000000000000000000000000000000000000000000003
			6f6e650000000000000000000000000000000000000000000000000000000000
			0000000000000000000000000000000000000000000000000000000000000003
			74776f0000000000000000000000000000000000000000000000000000000000
			0000000000000000000000000000000000000000000000000000000000000005
			7468726565000000000000000000000000000000000000000000000000000000`,
			`[{"type":"uint256[][]","value":[` +
				`{"type":"uint256[]","value":[{"type":"uint256","value":1},{"type":"uint256","value":2}]},` +
				`{"type":"uint256[]","value":[{"type":"uint256","value":3}]}]},` +
				`{"type":"string[]","value":[{"type":"string","value":"one"},{"type":"string","value":"two"},{"type":"string","value":"three"}]}]`,
		},
		// A static array of static tuples is encoded in the head, and a negative
		// integer is sign-extended.
		"static tuples": {
			`[{"name": "a", "type": "address"}, {"name": "s", "type": "tuple[2]", "components": [{"name": "b", "type": "bool"}, {"name": "c", "type": "int8"}]}, {"name": "d", "type": "bytes4"}]`,
			`000000000000000000000000c000000000000000000000000000000000000001
			0000000000000000000000000000000000000000000000000000000000000001
			ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff80
			0000000000000000000000000000000000000000000000000000000000000000
			000000000000000000000000000000000000000000000000000000000000007f
			a9059cbb00000000000000000000000000000000000000000000000000000000
			00000000000000000000000000000000000000000000000000000000000000ff`,
			`[{"name":"a","type":"address","value":"0xc000000000000000000000000000000000000001"},` +
				`{"name":"s","type":"(bool,int8)[2]","value":[` +
				`{"type":"(bool,int8)","value":[{"name":"b","type":"bool","value":true},{"name":"c","type":"int8","value":-128}]},` +
				`{"type":"(bool,int8)","value":[{"name":"b","type":"bool","value":false},{"name":"c","type":"int8","value":127}]}]},` +
				`{"name":"d","type":"bytes4","value":"0xa9059cbb"}]`,
		},
		// A dynamic tuple is encoded at an offset, and its dynamic fields at offsets
		// from its own start, as LiFi's bridge data is.
		"dynamic tuple": {
			`[{"name": "t", "type": "tuple", "components": [{"name": "id", "type": "bytes32"}, {"name": "bridge", "type": "string"}, {"name": "amount", "type": "uint256"}]}, {"name": "x", "type": "uint8"}]`,
			`0000000000000000000000000000000000000000000000000000000000000040
			0000000000000000000000000000000000000000000000000000000000000007
			1111111111111111111111111111111111111111111111111111111111111111
			0000000000000000000000000000000000000000000000000000000000000060
			0000000000000000000000000000000000000000000000000000000000000005
			0000000000000000000000000000000000000000000000000000000000000005
			72656c6179000000000000000000000000000000000000000000000000000000`,
			`[{"name":"t","type":"(bytes32,string,uint256)","value":[` +
				`{"name":"id","type":"bytes32","value":"0x1111111111111111111111111111111111111111111111111111111111111111"},` +
				`{"name":"bridge","type":"string","value":"relay"},` +
				`{"name":"amount","type":"uint256","value":5}]},` +
				`{"name":"x","type":"uint8","value":7}]`,
		},
		"no values": {`[]`, ``, `[]`},
	} {
		got, err := DecodeValues(params(t, test.inputs), words(t, test.data))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		b, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != test.want {
			t.Errorf("%s:\ngot  %s\nwant %s", name, b, test.want)
		}
	}
}

func TestDecodeValuesInvalid(t *testing.T) {
	const offset40 = `0000000000000000000000000000000000000000000000000000000000000040`
	for name, test := range map[string]struct {
		inputs string
		data   string
	}{
		"dirty address":  {`[{"type": "address"}]`, `010000000000000000000000c000000000000000000000000000000000000001`},
		"bool 2":         {`[{"type": "bool"}]`, `0000000000000000000000000000000000000000000000000000000000000002`},
		"uint8 256":      {`[{"type": "uint8"}]`, `0000000000000000000000000000000000000000000000000000000000000100`},
		"int8 128":       {`[{"type": "int8"}]`, `0000000000000000000000000000000000000000000000000000000000000080`},
		"int8 -129":      {`[{"type": "int8"}]`, `ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f`},
		"dirty bytes4":   {`[{"type": "bytes4"}]`, `a9059cbb00000000000000000000000000000000000000000000000000000001`},
		"short":          {`[{"type": "uint256"}, {"type": "uint256"}]`, `0000000000000000000000000000000000000000000000000000000000000001`},
		"short array":    {`[{"type": "uint256[3]"}]`, offset40 + offset40},
		"offset outside": {`[{"type": "bytes"}]`, `0000000000000000000000000000000000000000000000000000000000000040`},
		"long bytes":     {`[{"type": "bytes"}]`, `0000000000000000000000000000000000000000000000000000000000000020 0000000000000000000000000000000000000000000000000000000000000021`},
		"wide offset":    {`[{"type": "bytes"}]`, `0000000000000000000000000000000000000000000000010000000000000000`},
		"long array":     {`[{"type": "uint256[]"}]`, `0000000000000000000000000000000000000000000000000000000000000020 00000000000000000000000000000000000000000000000000000000ffffffff`},
		"huge static":    {`[{"type": "uint256[1099511627776][1099511627776]"}]`, offset40},
		"fixed":          {`[{"type": "fixed128x18"}]`, offset40},
		"invalid type":   {`[{"type": "uint7"}]`, offset40},
		// An array of a million empty tuples has no data.
		"empty tuples": {`[{"type": "tuple[]", "components": []}]`, `0000000000000000000000000000000000000000000000000000000000000020 00000000000000000000000000000000000000000000000000000000000f4240`},
	} {
		if got, err := DecodeValues(params(t, test.inputs), words(t, test.data)); err == nil {
			t.Errorf("%s: DecodeValues = %v, want an error", name, got)
		}
	}
}

// TestDecodeValuesBudget checks that data whose offsets point at the same data
// can't make DecodeValues decode an exponential number of values.
func TestDecodeValuesBudget(t *testing.T) {
	// Each level is an array of 64 elements whose offsets all point at the next
	// level, so 4 levels encode 64^4 = 16,777,216 values in about 8 KiB.
	const levels, n = 4, 64
	var data []byte
	typ := "uint256"
	for range levels {
		typ += "[]"
	}
	// Level i starts at offset 32 + i*(32 + 32*n), after the offset of the
	// argument, with its length, then n offsets relative to its elements, which
	// point at the next level, just after them.
	arg := Uint64(32)
	data = append(data, arg[:]...)
	for level := range levels {
		length := Uint64(n)
		data = append(data, length[:]...)
		for range n {
			next := Uint64(32 * n)
			if level == levels-1 {
				next = Uint64(1)
			}
			data = append(data, next[:]...)
		}
	}
	if _, err := DecodeValues(params(t, `[{"type": "`+typ+`"}]`), data); !errors.Is(err, errTooManyValues) {
		t.Errorf("DecodeValues: got error %v, want %v", err, errTooManyValues)
	}
}
