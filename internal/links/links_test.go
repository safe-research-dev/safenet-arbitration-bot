package links

import (
	"slices"
	"testing"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
)

func TestFields(t *testing.T) {
	a := ethrpc.MustParseAddress("0xa11ce00000000000000000000000000000000003")
	b := ethrpc.MustParseAddress("0xb0b0000000000000000000000000000000000004")
	// An ERC-20 transfer to a, with its address in a padded word, and a MultiSend
	// transaction that packs it after its operation byte.
	padded := append([]byte{0xa9, 0x05, 0x9c, 0xbb}, make([]byte, 12)...)
	padded = append(padded, a[:]...)
	packed := append([]byte{0x00}, a[:]...)

	tests := []struct {
		name string
		tx   safenet.SafeTransaction
		want []string
	}{
		{"none", safenet.SafeTransaction{To: b, Data: []byte{1, 2, 3}}, nil},
		{"to", safenet.SafeTransaction{To: a}, []string{FieldTo}},
		{"padded word", safenet.SafeTransaction{To: b, Data: padded}, []string{FieldData}},
		{"packed", safenet.SafeTransaction{To: b, Data: packed}, []string{FieldData}},
		{"refund receiver", safenet.SafeTransaction{To: b, RefundReceiver: a}, []string{FieldRefundReceiver}},
		{"gas token", safenet.SafeTransaction{To: b, GasToken: a}, []string{FieldGasToken}},
		{"all", safenet.SafeTransaction{To: a, Data: padded, RefundReceiver: a, GasToken: a}, []string{FieldTo, FieldData, FieldRefundReceiver, FieldGasToken}},
		{"cut short", safenet.SafeTransaction{To: b, Data: a[:19]}, nil},
	}
	for _, test := range tests {
		if got := Fields(&test.tx, a); !slices.Equal(got, test.want) {
			t.Errorf("%s: got %v, want %v", test.name, got, test.want)
		}
	}
}

func TestWhere(t *testing.T) {
	a := ethrpc.MustParseAddress("0xa11ce00000000000000000000000000000000003")
	b := ethrpc.MustParseAddress("0xb0b0000000000000000000000000000000000004")
	var word ethrpc.Hash
	copy(word[12:], a[:])
	var other ethrpc.Hash
	copy(other[12:], b[:])

	tests := []struct {
		name string
		log  ethrpc.Log
		want []string
	}{
		{"none", ethrpc.Log{Address: b, Topics: []ethrpc.Hash{other}, Data: other[:]}, nil},
		{"emitter", ethrpc.Log{Address: a}, []string{WhereEmitter}},
		{"topic", ethrpc.Log{Address: b, Topics: []ethrpc.Hash{other, word}}, []string{WhereTopic}},
		{"data", ethrpc.Log{Address: b, Data: append([]byte{1, 2}, a[:]...)}, []string{WhereData}},
		{"all", ethrpc.Log{Address: a, Topics: []ethrpc.Hash{word}, Data: word[:]}, []string{WhereEmitter, WhereTopic, WhereData}},
		{"cut short", ethrpc.Log{Address: b, Data: a[:19]}, nil},
	}
	for _, test := range tests {
		if got := Where(test.log, a); !slices.Equal(got, test.want) {
			t.Errorf("%s: got %v, want %v", test.name, got, test.want)
		}
	}
}

func TestSameLog(t *testing.T) {
	emitter := ethrpc.MustParseAddress("0x5afE000000000000000000000000000000000001")
	topic := ethrpc.Hash{0: 0xdd, 12: 0xff, 31: 1}
	log := ethrpc.Log{Address: emitter, Topics: []ethrpc.Hash{{0: 1}, topic}, Data: []byte{1, 2, 3}, LogIndex: 4}
	change := func(f func(*ethrpc.Log)) ethrpc.Log {
		l := log
		l.Topics = slices.Clone(log.Topics)
		l.Data = slices.Clone(log.Data)
		f(&l)
		return l
	}
	tests := []struct {
		name string
		log  ethrpc.Log
		want bool
	}{
		// A topic with other bytes before the address is the same log, since it is
		// compared as it was served.
		{"identical", change(func(*ethrpc.Log) {}), true},
		{"index", change(func(l *ethrpc.Log) { l.LogIndex = 5 }), false},
		{"emitter", change(func(l *ethrpc.Log) { l.Address = ethrpc.Address{1} }), false},
		{"topic", change(func(l *ethrpc.Log) { l.Topics[1][31] = 2 }), false},
		{"topic padding", change(func(l *ethrpc.Log) { l.Topics[1][0] = 0 }), false},
		{"fewer topics", change(func(l *ethrpc.Log) { l.Topics = l.Topics[:1] }), false},
		{"data", change(func(l *ethrpc.Log) { l.Data[2] = 4 }), false},
		{"longer data", change(func(l *ethrpc.Log) { l.Data = append(l.Data, 0) }), false},
	}
	for _, test := range tests {
		if got := sameLog(log, test.log); got != test.want {
			t.Errorf("%s: got %v, want %v", test.name, got, test.want)
		}
	}
}
