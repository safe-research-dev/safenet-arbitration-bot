package ethrpc

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// pruned is the JSON-RPC error code of geth's PrunedHistoryError, for block
// history that the node no longer has. It also answers eth_getLogs for pruned
// blocks.
const pruned = 4444

// missingState are parts of the messages of the errors that nodes answer a
// request for state that they have pruned with: geth's "missing trie node ..."
// "historical state ... is not available" and "pruned history unavailable",
// reth's "insufficient changesets to revert to block", and the public endpoints
// that answer for blocks that they don't serve with a message of their own,
// such as "Unknown state. First available state is ...".
var missingState = []string{
	"missing trie node", "historical state", "insufficient changesets", "pruned history unavailable",
	"unknown state", "only serves recent blocks", "outside the public history window", "archive requests require",
}

// MissingState reports whether err is the node's answer that it doesn't have
// the state of the block that was asked for, because it keeps only recent
// states. A revert is never one, since the contract chooses its reason. It says
// nothing about the chain, so it is not an answer to a read of the state: a
// caller must not read it as an account without code or storage. A client of
// default nodes sends such a request to the next node, and fails with an error
// that MissingState reports too, if none has the state.
func MissingState(err error) bool {
	rpcErr, ok := errors.AsType[*Error](err)
	if !ok || Transient(err) || Reverted(err) {
		return false
	}
	if rpcErr.Code == pruned {
		return true
	}
	message := strings.ToLower(rpcErr.Message)
	return slices.ContainsFunc(missingState, func(s string) bool { return strings.Contains(message, s) })
}

// kind is the part of a node's data that a request reads. A node can lack the
// state of a block and still serve its header or logs, so what a node lacked is
// remembered for each kind.
type kind int

const (
	kindState kind = iota
	kindHeader
	kindLogs
)

func kindOf(method string) kind {
	switch method {
	case "eth_getLogs":
		return kindLogs
	case "eth_getBlockByNumber":
		return kindHeader
	}
	return kindState
}

// lackKey is a node and the kind of data that it lacked.
type lackKey struct {
	url  string
	kind kind
}

// lack is a block whose data a node didn't have, and its answer.
type lack struct {
	block BlockNumber
	err   error
}

// blockOf returns the block that a request reads: its block number argument, or
// the start of a log filter's range, and false if it has neither.
func blockOf(params []any) (BlockNumber, bool) {
	for _, param := range params {
		switch p := param.(type) {
		case BlockNumber:
			return p, true
		case LogFilter:
			return p.FromBlock, true
		}
	}
	return 0, false
}

// lacking returns the answer of the node at url if it is known not to have the
// data of the kind at block: a node that lacked a block lacks older ones.
func (c *Client) lacking(url string, k kind, block BlockNumber) (error, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l, ok := c.lacks[lackKey{url, k}]
	return l.err, ok && block <= l.block
}

// chainMismatch is the error of a node that answers eth_chainId with another
// chain's ID, which the node's answer settles for good, unlike a failure to
// answer.
type chainMismatch struct{ got, want uint64 }

func (e chainMismatch) Error() string {
	return fmt.Sprintf("serves chain %d, want chain %d", e.got, e.want)
}

// unanswered marks the error of a sweep in which a node that may have the state
// failed to answer, so that it is a failure to get an answer (Transient), not
// the answer that no node has the state.
type unanswered struct{ error }

func (e unanswered) Unwrap() error { return e.error }

// isNull reports whether result, a pointer to a pointer that a request decoded
// into, is nil: the node answered null, which isn't an answer to a read of
// state, a header or logs.
func isNull(result any) bool {
	v := reflect.ValueOf(result)
	return v.Kind() == reflect.Pointer && v.Elem().Kind() == reflect.Pointer && v.Elem().IsNil()
}

// send is request to the client's node, or for a client of default nodes, to
// the first default node that serves the chain and isn't known to lack what the
// request reads, and when a node answers with a missing-state error, to the
// next one, until one answers or none is left. Once a read has moved past a
// node, a node that fails to answer, answers null, or answers a result that
// doesn't decode doesn't end it. A client of a configured node returns the
// error, since the configuration chose the node. It remembers the blocks that
// each node lacked, for each kind of read, so that a later read of one of them,
// or an older one, skips the node. If no node has the state, the error is the
// last node's, unless a node failed to answer, which makes it a transient one,
// since that node may have the state. A trace that a node can't serve says
// nothing about its other state, so it isn't sent on.
func (c *Client) send(ctx context.Context, result any, method string, params ...any) error {
	if !c.defaults || strings.HasPrefix(method, "debug_") {
		return c.request(ctx, c.url, result, method, params...)
	}
	k := kindOf(method)
	block, known := blockOf(params)
	moved := false
	var unreachable, missing error
	for _, url := range c.nodes {
		if c.wrongChain(url) {
			continue
		}
		if known {
			if err, skip := c.lacking(url, k, block); skip {
				moved, missing = true, err
				continue
			}
		}
		err := c.checkNode(ctx, url)
		// A canceled context ends the read, whether or not the check answered, so that
		// the next node's error doesn't hide the cancellation.
		if ctx.Err() != nil {
			return fmt.Errorf("%s: %w", method, ctx.Err())
		}
		if err != nil {
			if _, ok := errors.AsType[chainMismatch](err); !ok {
				moved, unreachable = true, err
			}
			continue
		}
		// Each attempt decodes into its own value, which the caller gets only from the
		// node that answers.
		attempt := result
		if result != nil {
			attempt = reflect.New(reflect.TypeOf(result).Elem()).Interface()
		}
		err = c.request(ctx, url, attempt, method, params...)
		// A failed attempt that a canceled context ended reports the cancellation, not
		// the node's error.
		if err != nil && ctx.Err() != nil {
			return fmt.Errorf("%s: %w", method, ctx.Err())
		}
		switch {
		case MissingState(err):
			moved, missing = true, err
			if known {
				c.remember(url, k, block, err)
			}
		case moved && Transient(err):
			unreachable = err
		case moved && err == nil && isNull(attempt):
			unreachable = fmt.Errorf("%s: null result from %s", method, url)
		default:
			if err == nil && result != nil {
				reflect.ValueOf(result).Elem().Set(reflect.ValueOf(attempt).Elem())
			}
			return err
		}
	}
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w", method, ctx.Err())
	}
	var at any = "the requested block"
	if known {
		at = fmt.Sprintf("block %d", block)
	}
	if unreachable != nil {
		return fmt.Errorf("a default node for chain %d that may have the state of %v failed to answer, try again later: %w", c.chainID, at, unanswered{unreachable})
	}
	if missing == nil {
		return fmt.Errorf("no default node for chain %d serves a read of %v", c.chainID, at)
	}
	return fmt.Errorf("no default node for chain %d has the state of %v, configure an archive RPC for it in rpcs: %w", c.chainID, at, missing)
}

// remember records that the node at url lacked the data of kind k at block.
func (c *Client) remember(url string, k kind, block BlockNumber, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l, ok := c.lacks[lackKey{url, k}]; !ok || block > l.block {
		if c.lacks == nil {
			c.lacks = make(map[lackKey]lack)
		}
		c.lacks[lackKey{url, k}] = lack{block, err}
	}
}

// wrongChain reports whether the node at url answered the chain check with
// another chain's ID.
func (c *Client) wrongChain(url string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mismatched[url]
}

// checkNode returns an error unless the node at url serves the client's chain.
// It remembers a node that passes, and one that answers with another chain's
// ID, but not one that fails to answer, since it may be fine later.
func (c *Client) checkNode(ctx context.Context, url string) error {
	c.mu.Lock()
	passed := c.checked[url]
	c.mu.Unlock()
	if passed {
		return nil
	}
	node := &Client{chainID: c.chainID, url: url, http: c.http}
	checkCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	err := node.checkChainID(checkCtx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := errors.AsType[chainMismatch](err); ok {
		c.mismatched[url] = true
	} else if err == nil {
		c.checked[url] = true
	}
	return err
}
