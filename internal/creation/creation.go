// Package creation finds when and how an account got its code.
package creation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
)

// Sources of the transaction that created an account.
const (
	// SourceReceipt is the receipt of a transaction with no recipient, which names
	// the account as the contract that it created.
	SourceReceipt = "receipt"
	// SourceTrace is the callTracer's trace of the block, which has a CREATE or
	// CREATE2 of the account that no revert undid.
	SourceTrace = "trace"
	// SourceDerived is a transaction whose call data has a call that deploys the
	// account with CREATE2 through a known deployer, since the address commits to
	// the deployer, the salt and the init code. It needs no trace.
	SourceDerived = "derived"
)

// Creation is how an account got its code.
type Creation struct {
	// Block is the first block at which the account has code, and BlockTime its
	// timestamp.
	Block     uint64    `json:"block"`
	BlockTime time.Time `json:"blockTime"`
	// TxHash, Sender, Deployer, Method and Source are nil if no transaction is
	// found, and Reason says why. Sender is the sender of the transaction, and
	// Deployer the account that executed the creation: the sender for a transaction
	// with no recipient, or else the contract that ran the CREATE or CREATE2.
	// Caller is the account that made the call that deploys, such as the Safe that
	// called a factory through execTransaction, or the sender for a direct call. It
	// is nil for a transaction with no recipient, and for a trace of a creation
	// that no call made. Method is "create" or "create2".
	TxHash   *ethrpc.Hash    `json:"txHash"`
	Sender   *ethrpc.Address `json:"sender"`
	Deployer *ethrpc.Address `json:"deployer"`
	Caller   *ethrpc.Address `json:"caller"`
	Method   *string         `json:"method"`
	Source   *string         `json:"source"`
	Reason   string          `json:"reason,omitempty"`
}

// ErrCodeChanged is the error of an account whose code at the first block that
// it has code isn't its code at the later block: it lost its code, or changed
// it, so that block says nothing about the code that it has now.
var ErrCodeChanged = errors.New("the account's code changed after the first block that it has code")

// Delegate returns the account that the code delegates to, if the code is an
// EIP-7702 delegation designator (0xef0100 and the 20 bytes of an address),
// which an externally owned account has instead of a contract's code.
func Delegate(code []byte) (ethrpc.Address, bool) {
	if len(code) != 23 || !bytes.HasPrefix(code, []byte{0xef, 0x01, 0x00}) {
		return ethrpc.Address{}, false
	}
	return ethrpc.Address(code[3:]), true
}

// Find returns how the account, which has code at block to, got it: the block,
// by bisection, and the transaction, from the receipts of the block's
// transactions with no recipient, or else from a trace of the block, or else
// from the call data of the block's transactions (see derive). It fails if a
// node fails to answer, such as for a rate limit, or doesn't serve the code of
// old blocks. A trace that a node can't serve, such as one that doesn't have
// the method, leaves the transaction out with the reason, as arbot simulate
// -trace does. It fails with ErrCodeChanged if the code at that block isn't the
// code at block to, such as for an account that lost its code and got it again:
// the block would be the start of an earlier incarnation. An account that was
// redeployed with the same code can have the block of either incarnation.
func Find(ctx context.Context, eth *ethrpc.Client, account ethrpc.Address, to ethrpc.BlockNumber) (*Creation, error) {
	block, err := eth.DeploymentBlock(ctx, account, to)
	if err != nil {
		return nil, fmt.Errorf("finding the block that %s was deployed in: %w", account, err)
	}
	first, err := eth.GetCode(ctx, account, ethrpc.BlockNumber(block))
	if err != nil {
		return nil, fmt.Errorf("reading the code of %s at block %d: %w", account, block, err)
	}
	latest, err := eth.GetCode(ctx, account, to)
	if err != nil {
		return nil, fmt.Errorf("reading the code of %s at block %d: %w", account, to, err)
	}
	if !bytes.Equal(first, latest) {
		return nil, fmt.Errorf("%w: it has code from block %d, but other code than at block %d", ErrCodeChanged, block, to)
	}
	c := &Creation{Block: block}
	if c.BlockTime, err = eth.BlockTime(ctx, ethrpc.BlockNumber(block)); err != nil {
		return nil, fmt.Errorf("reading the time of block %d: %w", block, err)
	}
	txs, err := eth.BlockTransactions(ctx, ethrpc.BlockNumber(block))
	if err != nil {
		return nil, fmt.Errorf("reading the transactions of block %d: %w", block, err)
	}
	c.Reason = fmt.Sprintf("no transaction of block %d created the account", block)
	if len(txs) == 0 {
		return c, nil
	}

	// Only a transaction with no recipient can have created the account itself.
	for _, tx := range txs {
		if tx.To != nil {
			continue
		}
		receipt, err := eth.GetTransactionReceipt(ctx, tx.Hash)
		if err != nil {
			return nil, fmt.Errorf("reading the receipt of transaction %s: %w", tx.Hash, err)
		}
		// A receipt of another transaction or block would bind the account to it.
		if receipt.TransactionHash != tx.Hash || receipt.BlockNumber != ethrpc.BlockNumber(block) {
			return nil, ethrpc.InvalidResponse(fmt.Errorf("the node returned a receipt that isn't that of transaction %s in block %d", tx.Hash, block))
		}
		if (receipt.Status == 1 || len(receipt.Root) > 0) && receipt.ContractAddress != nil && *receipt.ContractAddress == account {
			if err := needSenders(ethrpc.BlockNumber(block), tx.Hash, tx.From); err != nil {
				return nil, err
			}
			c.set(tx.Hash, tx.From, tx.From, nil, "create", SourceReceipt)
			return c, nil
		}
	}

	frames, reason, err := traceBlock(ctx, eth, ethrpc.BlockNumber(block), txs)
	if err != nil {
		return nil, err
	}
	// Since EIP-6780, a contract can be created and deleted in one transaction, and
	// created again in a later one of the block, so the first successful creation
	// can be a deleted one. With more than one, the transaction is unknown, also if
	// the trace is partial and the frames that the node returned show it.
	var creations []creationFrame
	var senders []ethrpc.Transaction
	for i, root := range frames {
		if root == nil {
			continue
		}
		found, err := find(root, nil, account)
		if err != nil {
			return nil, ethrpc.InvalidResponse(fmt.Errorf("tracing block %d: debug_traceBlockByNumber: transaction %s: %w", block, txs[i].Hash, err))
		}
		for _, f := range found {
			creations, senders = append(creations, f), append(senders, txs[i])
		}
	}
	switch {
	case len(creations) > 1:
		c.Reason = fmt.Sprintf("the trace of block %d has %d successful creations of the account, and a contract that is created and deleted in one transaction can be created again in a later one, so none is bound to the code that it has", block, len(creations))
		return c, nil
	case reason != "":
		// Without a whole trace, the call data of the block's transactions may still
		// show the creation.
		d, why, err := derive(ctx, eth, account, ethrpc.BlockNumber(block), txs)
		if err != nil {
			return nil, err
		}
		if d == nil {
			c.Reason = reason + ", and " + why
			return c, nil
		}
		if err := needSenders(ethrpc.BlockNumber(block), d.tx.Hash, d.tx.From, d.deployer, d.caller); err != nil {
			return nil, err
		}
		c.set(d.tx.Hash, d.tx.From, d.deployer, &d.caller, "create2", SourceDerived)
	case len(creations) == 1:
		create, tx := creations[0], senders[0]
		var caller *ethrpc.Address
		if create.parent != nil {
			caller = &create.parent.From
		}
		accounts := []ethrpc.Address{tx.From, create.frame.From}
		if caller != nil {
			accounts = append(accounts, *caller)
		}
		if err := needSenders(ethrpc.BlockNumber(block), tx.Hash, accounts...); err != nil {
			return nil, err
		}
		c.set(tx.Hash, tx.From, create.frame.From, caller, strings.ToLower(create.frame.Type), SourceTrace)
	}
	return c, nil
}

// needSenders returns an invalid response error if one of the accounts that a
// creation is attributed to is the zero address, which the node's answer leaves
// when it has no from field.
func needSenders(block ethrpc.BlockNumber, tx ethrpc.Hash, accounts ...ethrpc.Address) error {
	for _, a := range accounts {
		if a == (ethrpc.Address{}) {
			return ethrpc.InvalidResponse(fmt.Errorf("the node's answer for transaction %s of block %d has no sender or deployer", tx, block))
		}
	}
	return nil
}

// set records the transaction that created the account.
func (c *Creation) set(hash ethrpc.Hash, sender, deployer ethrpc.Address, caller *ethrpc.Address, method, source string) {
	c.TxHash, c.Sender, c.Deployer, c.Caller, c.Method, c.Source, c.Reason = &hash, &sender, &deployer, caller, &method, &source, ""
}

// creationFrame is a CREATE or CREATE2 of an account that no revert undid, and
// the frame of the call that made it, which is nil for the top frame.
type creationFrame struct {
	frame, parent *ethrpc.CallFrame
}

// find returns the CREATE and CREATE2 frames of account in the frame and the
// calls that it makes, in order, if no revert undid them: a frame with an
// error, and the calls in it, are left out. parent is the frame that made f. A
// successful creation frame without the account that it created is an error,
// since it could be the account's.
func find(f, parent *ethrpc.CallFrame, account ethrpc.Address) ([]creationFrame, error) {
	if f.Error != "" {
		return nil, nil
	}
	var found []creationFrame
	if typ := strings.ToUpper(f.Type); typ == "CREATE" || typ == "CREATE2" {
		if f.To == nil {
			return nil, errors.New("a successful creation has no created account")
		}
		if *f.To == account {
			found = append(found, creationFrame{f, parent})
		}
	}
	for i := range f.Calls {
		more, err := find(&f.Calls[i], f, account)
		if err != nil {
			return nil, err
		}
		found = append(found, more...)
	}
	return found, nil
}

// traceBlock returns the callTracer's trace of each of the transactions of the
// block, in order, with debug_traceBlockByNumber. Most public nodes don't serve
// traces, so a node's answer that it can't trace the block, such as that it
// doesn't serve the method or the block's state, or that the trace timed out,
// and a refusal with an HTTP error status other than 429, such as a 401 page or
// a 503, give no frames and the error as the reason. A transaction that the
// node couldn't trace gives no frame for it and the reason, and the frames of
// the others. A rate limit, a dropped connection, a response that isn't
// JSON-RPC, and a result that isn't a callTracer trace of the block's
// transactions fail, since the node may serve traces.
func traceBlock(ctx context.Context, eth *ethrpc.Client, block ethrpc.BlockNumber, txs []ethrpc.Transaction) (frames []*ethrpc.CallFrame, reason string, err error) {
	var traced []struct {
		TxHash *ethrpc.Hash      `json:"txHash"`
		Result *ethrpc.CallFrame `json:"result"`
		Error  string            `json:"error"`
	}
	err = eth.RawRequest(ctx, &traced, "debug_traceBlockByNumber", block, map[string]any{"tracer": "callTracer"})
	switch {
	case err == nil:
	case ethrpc.TraceUnavailable(err):
		return nil, fmt.Sprintf("the trace of block %d isn't available: %v", block, err), nil
	default:
		return nil, "", fmt.Errorf("tracing block %d: %w", block, err)
	}
	if len(traced) != len(txs) {
		return nil, "", ethrpc.InvalidResponse(fmt.Errorf("tracing block %d: debug_traceBlockByNumber: got %d traces for %d transactions", block, len(traced), len(txs)))
	}
	for i, t := range traced {
		// A trace of another transaction would bind the account to it.
		if t.TxHash != nil && *t.TxHash != txs[i].Hash {
			return nil, "", ethrpc.InvalidResponse(fmt.Errorf("tracing block %d: debug_traceBlockByNumber: trace %d is of transaction %s, not %s", block, i, t.TxHash, txs[i].Hash))
		}
		// A trace item has a result or says why it has none, not both.
		if (t.Result == nil) == (t.Error == "") {
			return nil, "", ethrpc.InvalidResponse(fmt.Errorf("tracing block %d: debug_traceBlockByNumber: trace %d has both a result and an error, or neither", block, i))
		}
		if t.Result == nil {
			// The frames of the other transactions are still the node's answer.
			if reason == "" {
				reason = fmt.Sprintf("the node couldn't trace transaction %s of block %d: %s", txs[i].Hash, block, t.Error)
			}
			frames = append(frames, nil)
			continue
		}
		if err := t.Result.Check(); err != nil {
			return nil, "", ethrpc.InvalidResponse(fmt.Errorf("tracing block %d: debug_traceBlockByNumber: %w", block, err))
		}
		frames = append(frames, t.Result)
	}
	return frames, reason, nil
}
