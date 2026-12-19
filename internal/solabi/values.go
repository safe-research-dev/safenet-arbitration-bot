package solabi

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"strconv"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
)

// Value is a value that DecodeValues decoded.
type Value struct {
	// Name is the name of the parameter or tuple field that the value is for, and
	// is empty for an array element or a parameter without a name.
	Name string `json:"name,omitempty"`
	// Type is the value's canonical type, such as "uint256" or "(address,bytes)[]".
	Type string `json:"type"`
	// Value is the value: an ethrpc.Address for an address, a bool, a *big.Int for
	// an integer, ethrpc.Bytes for bytes, a bytesN or a function, a string, and a
	// []Value of the elements or fields of an array or tuple.
	Value any `json:"value"`
}

// maxValues is the most values that DecodeValues decodes from one input. The
// offsets of dynamic values can point at the same data, so a short input can
// encode an exponential number of values.
const maxValues = 100_000

// errTooManyValues is the error for data that encodes more than maxValues
// values.
var errTooManyValues = fmt.Errorf("solabi: data encodes more than %d values", maxValues)

// DecodeValues decodes data as the ABI encoding of a tuple of values of the
// types of params, such as the arguments of a function after its selector,
// strictly: it fails unless each value is the canonical encoding of a value of
// its type, as the Solidity ABI decoder v2 requires, such as an address whose
// word has 12 zero bytes before it, or a bool that is 0 or 1. Data after the
// values is ignored, as the Solidity decoder ignores it. It fails for the fixed
// and ufixed types, which Solidity doesn't implement.
func DecodeValues(params []ABIParam, data []byte) ([]Value, error) {
	types := make([]abiType, len(params))
	for i, p := range params {
		t, err := parseType(p)
		if err != nil {
			return nil, err
		}
		types[i] = t
	}
	d := &valueDecoder{budget: maxValues}
	return d.tuple(types, data)
}

// abiType is a parsed ABI type.
type abiType struct {
	// name is the name of the parameter or field of the type.
	name string
	// canonical is the canonical type, as in a signature.
	canonical string
	// base and bits are those of an elementary type, such as "uint" and 256, where
	// bits is the size in bytes of a bytesN.
	base string
	bits int
	// components are the field types of a tuple, which has the base "tuple".
	components []abiType
	// elem is the element type of an array, whose length is -1 if it is dynamic.
	elem   *abiType
	length int
}

// parseType parses the type of p.
func parseType(p ABIParam) (abiType, error) {
	if _, err := p.canonicalType(); err != nil {
		return abiType{}, err
	}
	m := typePattern.FindStringSubmatch(p.Type)
	base, size, arrays := m[1], m[2], m[3]
	t := abiType{base: base}
	if base == "tuple" {
		for _, c := range p.Components {
			ct, err := parseType(c)
			if err != nil {
				return abiType{}, err
			}
			t.components = append(t.components, ct)
		}
		t.canonical, _ = tupleType(p.Components)
	} else {
		t.canonical = base + size
		switch base {
		case "fixed", "ufixed":
			return abiType{}, fmt.Errorf("solabi: type %s isn't supported", p.Type)
		case "uint", "int", "bytes":
			if size != "" {
				t.bits, _ = strconv.Atoi(size)
			}
		}
	}
	// The suffixes wrap the type from the left: T[2][] is a dynamic array of T[2].
	for len(arrays) > 0 {
		end := 1
		for arrays[end] != ']' {
			end++
		}
		length := -1
		if end > 1 {
			n, err := strconv.Atoi(arrays[1:end])
			if err != nil || n < 0 {
				return abiType{}, fmt.Errorf("solabi: invalid array length in %q", p.Type)
			}
			length = n
		}
		elem := t
		t = abiType{canonical: elem.canonical + arrays[:end+1], elem: &elem, length: length}
		arrays = arrays[end+1:]
	}
	t.name = p.Name
	if t.elem != nil {
		t.elem.name = ""
	}
	return t, nil
}

// dynamic reports whether values of the type are encoded after the head of
// their tuple.
func (t abiType) dynamic() bool {
	switch {
	case t.elem != nil:
		return t.length < 0 || t.elem.dynamic()
	case t.base == "tuple":
		for _, c := range t.components {
			if c.dynamic() {
				return true
			}
		}
		return false
	}
	return t.base == "string" || (t.base == "bytes" && t.bits == 0)
}

// headSize returns the size of the type's encoding in the head of its tuple, or
// -1 if it is larger than any data, which a length in the type can make it.
func (t abiType) headSize() int {
	if t.dynamic() {
		return 32
	}
	const limit = 1 << 40
	switch {
	case t.elem != nil:
		elem := t.elem.headSize()
		if elem < 0 || (elem > 0 && t.length > limit/elem) {
			return -1
		}
		return t.length * elem
	case t.base == "tuple":
		size := 0
		for _, c := range t.components {
			s := c.headSize()
			if s < 0 || size+s > limit {
				return -1
			}
			size += s
		}
		return size
	}
	return 32
}

// valueDecoder decodes values, counting down budget by the values that it
// decodes.
type valueDecoder struct {
	budget int
}

// tuple decodes a tuple of values of types from data, which starts at the
// tuple's head.
func (d *valueDecoder) tuple(types []abiType, data []byte) ([]Value, error) {
	values := make([]Value, len(types))
	pos := 0
	for i, t := range types {
		d.budget--
		if d.budget < 0 {
			return nil, errTooManyValues
		}
		var (
			v   any
			err error
		)
		if t.dynamic() {
			var offset uint64
			if offset, err = word64(data, pos, "offset"); err == nil {
				if offset > uint64(len(data)) {
					err = fmt.Errorf("solabi: offset %d exceeds data of %d bytes", offset, len(data))
				} else {
					v, err = d.dynamicValue(t, data[offset:])
				}
			}
			pos += 32
		} else {
			size := t.headSize()
			if size < 0 || pos+size > len(data) {
				return nil, fmt.Errorf("solabi: data of %d bytes has no %s at offset %d", len(data), t.canonical, pos)
			}
			v, err = d.staticValue(t, data[pos:pos+size])
			pos += size
		}
		if err != nil {
			return nil, err
		}
		values[i] = Value{Name: t.name, Type: t.canonical, Value: v}
	}
	return values, nil
}

// dynamicValue decodes a value of the dynamic type t from data, which starts
// where the value's offset points.
func (d *valueDecoder) dynamicValue(t abiType, data []byte) (any, error) {
	switch {
	case t.elem != nil && t.length >= 0:
		return d.array(*t.elem, t.length, data)
	case t.elem != nil:
		n, err := word64(data, 0, "array length")
		if err != nil {
			return nil, err
		}
		if size := uint64(t.elem.headSize()); size > 0 && n > uint64(len(data)-32)/size {
			return nil, fmt.Errorf("solabi: array of %d elements exceeds data of %d bytes", n, len(data))
		}
		if n > maxValues {
			return nil, errTooManyValues
		}
		return d.array(*t.elem, int(n), data[32:])
	case t.base == "tuple":
		return d.tuple(t.components, data)
	}
	// bytes or string.
	n, err := word64(data, 0, "length")
	if err != nil {
		return nil, err
	}
	if n > uint64(len(data)-32) {
		return nil, fmt.Errorf("solabi: %s of %d bytes exceeds data of %d bytes", t.base, n, len(data))
	}
	b := ethrpc.Bytes(data[32 : 32+n])
	if t.base == "string" {
		return string(b), nil
	}
	return b, nil
}

// staticValue decodes a value of the static type t from data, which is its
// encoding.
func (d *valueDecoder) staticValue(t abiType, data []byte) (any, error) {
	switch {
	case t.elem != nil:
		return d.array(*t.elem, t.length, data)
	case t.base == "tuple":
		return d.tuple(t.components, data)
	}
	w := data[:32]
	switch t.base {
	case "address":
		if !isZero(w[:12]) {
			return nil, fmt.Errorf("solabi: 0x%x is not an address", w)
		}
		return ethrpc.Address(w[12:]), nil
	case "bool":
		if !isZero(w[:31]) || w[31] > 1 {
			return nil, fmt.Errorf("solabi: 0x%x is not a bool", w)
		}
		return w[31] == 1, nil
	case "uint":
		x := new(big.Int).SetBytes(w)
		if x.BitLen() > t.bits {
			return nil, fmt.Errorf("solabi: 0x%x is not a uint%d", w, t.bits)
		}
		return x, nil
	case "int":
		x := new(big.Int).SetBytes(w)
		if w[0]&0x80 != 0 {
			x.Sub(x, new(big.Int).Lsh(big.NewInt(1), 256))
		}
		limit := new(big.Int).Lsh(big.NewInt(1), uint(t.bits-1))
		if x.Cmp(limit) >= 0 || x.Cmp(new(big.Int).Neg(limit)) < 0 {
			return nil, fmt.Errorf("solabi: 0x%x is not an int%d", w, t.bits)
		}
		return x, nil
	case "bytes", "function":
		n := t.bits
		if t.base == "function" {
			n = 24
		}
		if !isZero(w[n:]) {
			return nil, fmt.Errorf("solabi: 0x%x is not a %s", w, t.canonical)
		}
		return ethrpc.Bytes(w[:n:n]), nil
	}
	return nil, fmt.Errorf("solabi: type %s isn't supported", t.canonical)
}

// word64 returns the word at pos in data as an unsigned integer that must fit
// in 64 bits, such as an offset or a length, which what names.
func word64(data []byte, pos int, what string) (uint64, error) {
	if pos+32 > len(data) {
		return 0, fmt.Errorf("solabi: data of %d bytes has no %s at offset %d", len(data), what, pos)
	}
	w := data[pos : pos+32]
	if !isZero(w[:24]) {
		return 0, errors.New("solabi: " + what + " does not fit in 64 bits")
	}
	return binary.BigEndian.Uint64(w[24:]), nil
}

// array decodes an array of n elements of type elem from data, which starts at
// the array's head.
func (d *valueDecoder) array(elem abiType, n int, data []byte) (any, error) {
	// An element can have no size, such as an empty tuple, so the data doesn't
	// bound n.
	if n > d.budget {
		return nil, errTooManyValues
	}
	types := make([]abiType, n)
	for i := range types {
		types[i] = elem
	}
	return d.tuple(types, data)
}
