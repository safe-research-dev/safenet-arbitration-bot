// Package links finds where an address appears in the history of a Safe.
package links

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/events"
	"github.com/safe-research/safenet-arbitration-bot/internal/safenet"
)

// The fields of a Safe transaction that Fields reports.
const (
	FieldTo             = "to"
	FieldData           = "data"
	FieldRefundReceiver = "refundReceiver"
	FieldGasToken       = "gasToken"
)

// Fields returns the fields of the Safe transaction tx that name the address a,
// in the order above, or nil if none does.
//
// The data names a only if it has the 20 bytes of a anywhere, so it finds an
// address in a padded ABI word, in the packed transactions of a MultiSend, and
// in the data of a call nested in another. It also matches 20 bytes that merely
// look like the address, which a caller can tell from the decoded calls.
func Fields(tx *safenet.SafeTransaction, a ethrpc.Address) []string {
	var fields []string
	if tx.To == a {
		fields = append(fields, FieldTo)
	}
	if bytes.Contains(tx.Data, a[:]) {
		fields = append(fields, FieldData)
	}
	if tx.RefundReceiver == a {
		fields = append(fields, FieldRefundReceiver)
	}
	if tx.GasToken == a {
		fields = append(fields, FieldGasToken)
	}
	return fields
}

// The roles that a transaction has in the history of a Safe.
const (
	// RoleCreation is the transaction that created the Safe's account.
	RoleCreation = "creation"
	// RoleExecution is a transaction that executed a Safe transaction.
	RoleExecution = "execution"
	// RoleInflow is a transaction that brought the Safe tokens or native currency.
	RoleInflow = "inflow"
)

// The places of a log that can name an address.
const (
	WhereEmitter = "emitter"
	WhereTopic   = "topic"
	WhereData    = "data"
)

// Log is a log of a transaction that names an address.
type Log struct {
	LogIndex uint64         `json:"logIndex"`
	Emitter  ethrpc.Address `json:"emitter"`
	// Where are the places of the log that name the address, in the order of the
	// constants above.
	Where []string `json:"where"`
	// Event is the name of the well-known event that the log is, or empty if it
	// isn't one. Any contract can emit a log that has the signature of one.
	Event string `json:"event,omitempty"`
}

// Transaction is a transaction of a Safe's history whose logs were searched for
// an address.
type Transaction struct {
	TxHash ethrpc.Hash `json:"txHash"`
	Block  uint64      `json:"block"`
	// Roles are the roles that the transaction has, in the order of the constants
	// above.
	Roles []string `json:"roles"`
	// Proposal is whether the transaction executed the request's own Safe
	// transaction, which is onchain data (§ 2.8) and not a prior link. It is left
	// out if it didn't.
	Proposal bool           `json:"proposal,omitempty"`
	From     ethrpc.Address `json:"from"`
	// To is null for a transaction that creates a contract.
	To *ethrpc.Address `json:"to"`
	// Logs are the logs that name the address, which is none if no log does. A
	// transaction that reverted has no logs.
	Logs []Log `json:"logs"`
}

// Candidate is a transaction to search, as it was found.
type Candidate struct {
	// Block is the block that it was found in, which its receipt must be in.
	Block uint64
	// Roles are the roles that it has, in the order of the constants above.
	Roles []string
	// Logs are the logs that it was found by, as the node served them in a scan,
	// which the receipt must have too, byte for byte.
	Logs []ethrpc.Log
	// Proposal is whether it executed the request's own Safe transaction.
	Proposal bool
}

// sameLog reports whether the logs have the same block, block hash, index,
// emitter, topics, and data, byte for byte. A log of the same height in another
// block is another log.
func sameLog(a, b ethrpc.Log) bool {
	return a.BlockNumber == b.BlockNumber && a.BlockHash == b.BlockHash && a.LogIndex == b.LogIndex && a.Address == b.Address &&
		slices.Equal(a.Topics, b.Topics) && bytes.Equal(a.Data, b.Data)
}

// Search reads the receipts of the candidates, by transaction hash, and returns
// them in order, with the logs that name the address a.
//
// A log names a if it was emitted by a, or if a topic or its data has the 20
// bytes of a anywhere. The candidates are found in blocks up to safeBlock, the
// request's Safe block, and a receipt must be in the block that they were found
// in and not after safeBlock, so no transaction after it is searched. A receipt
// that doesn't fit what the candidate was found by is an invalid response of
// the node (see ethrpc.InvalidResponse), not a transaction with no logs: it is
// of another transaction or block, is after safeBlock, has no logs array, or
// lacks a log that the candidate was found by, with the same block hash.
func Search(ctx context.Context, eth *ethrpc.Client, a ethrpc.Address, safeBlock uint64, candidates map[ethrpc.Hash]*Candidate) ([]Transaction, error) {
	found := []Transaction{}
	for hash, c := range candidates {
		receipt, err := eth.GetTransactionReceipt(ctx, hash)
		if err != nil {
			return nil, err
		}
		if receipt.TransactionHash != hash {
			return nil, ethrpc.InvalidResponse(fmt.Errorf("the node returned the receipt of transaction %s, not %s", receipt.TransactionHash, hash))
		}
		if uint64(receipt.BlockNumber) > safeBlock {
			return nil, ethrpc.InvalidResponse(fmt.Errorf("the node returned the receipt of transaction %s in block %d, after the Safe block %d", hash, receipt.BlockNumber, safeBlock))
		}
		if uint64(receipt.BlockNumber) != c.Block {
			return nil, ethrpc.InvalidResponse(fmt.Errorf("the node returned the receipt of transaction %s in block %d, but it was found in block %d", hash, receipt.BlockNumber, c.Block))
		}
		if receipt.Logs == nil {
			return nil, ethrpc.InvalidResponse(fmt.Errorf("the node returned the receipt of transaction %s without a logs array", hash))
		}
		for _, found := range c.Logs {
			if !slices.ContainsFunc(receipt.Logs, func(l ethrpc.Log) bool { return sameLog(l, found) }) {
				return nil, ethrpc.InvalidResponse(fmt.Errorf("the receipt of transaction %s has no log %d that is the one it was found by", hash, found.LogIndex))
			}
		}
		t := Transaction{TxHash: hash, Block: uint64(receipt.BlockNumber), Roles: c.Roles, Proposal: c.Proposal, From: receipt.From, To: receipt.To, Logs: []Log{}}
		for _, log := range receipt.Logs {
			if where := Where(log, a); where != nil {
				l := Log{LogIndex: uint64(log.LogIndex), Emitter: log.Address, Where: where}
				if event := events.Decode(log); event != nil {
					l.Event = event.Name
				}
				t.Logs = append(t.Logs, l)
			}
		}
		found = append(found, t)
	}
	slices.SortFunc(found, func(a, b Transaction) int {
		return cmp.Or(cmp.Compare(a.Block, b.Block), bytes.Compare(a.TxHash[:], b.TxHash[:]))
	})
	return found, nil
}

// Where returns the places of the log that name the address a, or nil if none
// does.
func Where(log ethrpc.Log, a ethrpc.Address) []string {
	var where []string
	if log.Address == a {
		where = append(where, WhereEmitter)
	}
	for _, topic := range log.Topics {
		if bytes.Contains(topic[:], a[:]) {
			where = append(where, WhereTopic)
			break
		}
	}
	if bytes.Contains(log.Data, a[:]) {
		where = append(where, WhereData)
	}
	return where
}
