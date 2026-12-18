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
