// Package etherscan is a client for Etherscan's records of verified contracts,
// on every network that Etherscan's block explorers cover.
//
// Etherscan's API needs a key. Without one, the client calls the
// get_contract_source tool of Etherscan's public MCP server instead, which has
// the same records, but is rate limited. A tool call is a JSON-RPC request over
// HTTP.
//
// Etherscan is an offchain source (Charter § 3.4). Its records are public, and
// anyone can check them on the contract's page. Unlike Sourcify, it doesn't
// return the code that it verified, or when it verified it, so callers can't
// check that its record is of the contract's code at a block.
package etherscan

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/safe-research/safenet-arbitration-bot/internal/ethrpc"
	"github.com/safe-research/safenet-arbitration-bot/internal/httpretry"
	"github.com/safe-research/safenet-arbitration-bot/internal/keccak256"
	"github.com/safe-research/safenet-arbitration-bot/internal/sourcify"
)

// The default URLs of a client.
const (
	// DefaultURL is the URL of Etherscan's public MCP server, which needs no API
	// key.
	DefaultURL = "https://mcp-keyless.etherscan.io/mcp"
	// DefaultAPIURL is the URL of Etherscan's API, which needs a key.
	DefaultAPIURL = "https://api.etherscan.io/v2/api"
)

// maxResponseSize is the largest response that the client accepts, which has
// the contract's sources twice.
const maxResponseSize = 32 << 20

// notVerified is the ABI that Etherscan returns for a contract that it hasn't
// verified, and for an account without code.
const notVerified = "Contract source code not verified"

// ErrNotFound is the error for a contract that Etherscan hasn't verified.
var ErrNotFound = errors.New("contract not verified")

// explorers are the base URLs of Etherscan's block explorers for the networks
// that the Charter covers, by chain ID.
var explorers = map[uint64]string{
	ethrpc.Mainnet: "https://etherscan.io",
	100:            "https://gnosisscan.io",
	42161:          "https://arbiscan.io",
}

// Contract is a contract that Etherscan verified.
type Contract struct {
	// Name is the name of the contract that was compiled, such as "Safe", with the
	// path of its file, such as "contracts/Safe.sol:Safe", if Etherscan has it.
	Name string
	// Compiler is the compiler version.
	Compiler string
	// SimilarMatch is the address of the contract with similar code whose sources
	// Etherscan shows for this one, or empty if it verified this one itself.
	SimilarMatch string
	// Sources are the source files, in the order of their paths.
	Sources []sourcify.File
}

// Client fetches verified contracts from Etherscan.
type Client struct {
	http *http.Client
	// url is the URL of the API if key is set, and of the MCP server otherwise.
	url, key string
}

// NewClient returns a client for Etherscan's API at url with the API key key,
// or if key is empty, for the MCP server at url. An empty url means
// DefaultAPIURL or DefaultURL.
func NewClient(url, key string) *Client {
	if key != "" {
		return &Client{http: httpretry.Client, url: cmp.Or(url, DefaultAPIURL), key: key}
	}
	return &Client{http: httpretry.Client, url: cmp.Or(url, DefaultURL)}
}

// Contract returns the contract that Etherscan verified at address on the chain
// with the given ID, or ErrNotFound. Any other answer that has no sources is a
// failure, so that an error is never read as a contract that isn't verified.
func (c *Client) Contract(ctx context.Context, chainID uint64, address ethrpc.Address) (*Contract, error) {
	arguments := map[string]string{
		"chainid": strconv.FormatUint(chainID, 10),
		"address": address.String(),
	}
	var answer []byte
	var err error
	if c.key != "" {
		answer, err = c.get(ctx, arguments)
	} else {
		answer, err = c.call(ctx, "get_contract_source", arguments)
	}
	if err != nil {
		return nil, err
	}
	// Errors have the status "0", and their result is a string.
	var r struct {
		Status string          `json:"status"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(answer, &r); err != nil {
		return nil, fmt.Errorf("decoding answer: %w: %q", err, snippet(answer))
	}
	if r.Status != "1" {
		return nil, fmt.Errorf("the server failed: %q", snippet(answer))
	}
	var records []struct {
		SourceCode       string
		ABI              string
		ContractName     string
		CompilerVersion  string
		ContractFileName string
		SimilarMatch     string
	}
	if err := json.Unmarshal(r.Result, &records); err != nil {
		return nil, fmt.Errorf("decoding contract: %w: %q", err, snippet(answer))
	}
	if len(records) != 1 {
		return nil, fmt.Errorf("answer has %d contracts, want 1", len(records))
	}
	record := records[0]
	if record.SourceCode == "" {
		if record.ABI == notVerified {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("answer has no source code: %q", snippet(answer))
	}

	contract := &Contract{
		Name:         record.ContractName,
		Compiler:     record.CompilerVersion,
		SimilarMatch: record.SimilarMatch,
	}
	if record.ContractFileName != "" {
		contract.Name = record.ContractFileName + ":" + record.ContractName
	}
	extension := ".sol"
	if strings.HasPrefix(record.CompilerVersion, "vyper") {
		extension = ".vy"
	}
	path := cmp.Or(record.ContractFileName, record.ContractName+extension)
	if contract.Sources, err = sources(record.SourceCode, path); err != nil {
		return nil, err
	}
	return contract, nil
}

// sources returns the source files in the source code of a record, in the order
// of their paths. The code is one of:
//
//   - the compiler's standard JSON input, in an extra pair of braces;
//   - a JSON object of the files, by path;
//   - the text of a single file, which gets the path path.
func sources(code, path string) ([]sourcify.File, error) {
	type files map[string]struct {
		Content *string `json:"content"`
	}
	var byPath files
	trimmed := strings.TrimSpace(code)
	switch {
	case strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}"):
		var input struct {
			Sources files `json:"sources"`
		}
		if err := json.Unmarshal([]byte(trimmed[1:len(trimmed)-1]), &input); err != nil {
			return nil, fmt.Errorf("decoding the compiler input: %w", err)
		}
		byPath = input.Sources
	case strings.HasPrefix(trimmed, "{"):
		if err := json.Unmarshal([]byte(trimmed), &byPath); err != nil {
			return nil, fmt.Errorf("decoding the source files: %w", err)
		}
	default:
		return []sourcify.File{{Path: path, Content: code}}, nil
	}
	if len(byPath) == 0 {
		return nil, errors.New("the record has no source files")
	}
	var list []sourcify.File
	for _, p := range slices.Sorted(maps.Keys(byPath)) {
		content := byPath[p].Content
		if content == nil {
			return nil, fmt.Errorf("source file %q has no content", p)
		}
		list = append(list, sourcify.File{Path: p, Content: *content})
	}
	return list, nil
}

// get requests the source code of a contract from the API and returns its
// answer.
func (c *Client) get(ctx context.Context, arguments map[string]string) ([]byte, error) {
	u, err := url.Parse(c.url)
	if err != nil {
		return nil, err
	}
	query := u.Query()
	query.Set("module", "contract")
	query.Set("action", "getsourcecode")
	query.Set("apikey", c.key)
	for name, value := range arguments {
		query.Set(name, value)
	}
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	data, _, err := c.do(req)
	return data, err
}

// call calls a tool of the MCP server and returns the text of its result.
func (c *Client) call(ctx context.Context, tool string, arguments map[string]string) ([]byte, error) {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": tool, "arguments": arguments},
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	data, contentType, err := c.do(req)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(contentType, "text/event-stream") {
		data = lastEvent(data)
	}
	var r struct {
		Result *struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("decoding response: %w: %q", err, snippet(data))
	}
	switch {
	case r.Error != nil:
		return nil, fmt.Errorf("error %d: %q", r.Error.Code, r.Error.Message)
	case r.Result == nil || len(r.Result.Content) != 1 || r.Result.Content[0].Type != "text":
		return nil, fmt.Errorf("unexpected response: %q", snippet(data))
	case r.Result.IsError:
		return nil, fmt.Errorf("the server failed: %q", snippet([]byte(r.Result.Content[0].Text)))
	}
	return []byte(r.Result.Content[0].Text), nil
}

// do sends req and returns the body and content type of its response. Its
// errors don't have the URL, which can have the API key.
func (c *Client) do(req *http.Request) ([]byte, string, error) {
	resp, err := c.http.Do(req)
	if urlError, ok := errors.AsType[*url.Error](err); ok {
		return nil, "", fmt.Errorf("requesting %s: %w", c.url, urlError.Err)
	}
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	switch {
	case err != nil:
		return nil, "", err
	case resp.StatusCode != http.StatusOK:
		return nil, "", fmt.Errorf("HTTP %s: %q", resp.Status, snippet(data))
	case len(data) > maxResponseSize:
		return nil, "", fmt.Errorf("response exceeds %d bytes", maxResponseSize)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// lastEvent returns the data of the last event of a stream of server-sent
// events, which is the response: any before it are notifications.
func lastEvent(stream []byte) []byte {
	var last, data []byte
	for line := range bytes.Lines(stream) {
		line = bytes.TrimRight(line, "\r\n")
		if len(line) == 0 {
			data = nil
		} else if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = append(append(data, bytes.TrimPrefix(value, []byte(" "))...), '\n')
			last = data
		}
	}
	return last
}

// Fetch looks up the contract at address on the chain with the given ID, whose
// code is code. It returns the contract that Etherscan verified, or nil if the
// account has no code or Etherscan hasn't verified it. Nothing in Etherscan's
// record shows which code it verified, so the caller must check that the
// account's code hasn't changed since.
func Fetch(ctx context.Context, client *Client, chainID uint64, address ethrpc.Address, code ethrpc.Bytes) (*sourcify.Lookup, *Contract, error) {
	lookup := &sourcify.Lookup{Address: address, CodeHash: keccak256.Hash(code), CodeSize: len(code)}
	if len(code) == 0 {
		lookup.Status = sourcify.NoCode
		return lookup, nil, nil
	}

	lookup.Source = &sourcify.Record{Name: "etherscan", URL: client.url, ObservedAt: time.Now().UTC().Truncate(time.Second)}
	if explorer, ok := explorers[chainID]; ok {
		lookup.Source.Page = explorer + "/address/" + address.String() + "#code"
	}
	contract, err := client.Contract(ctx, chainID, address)
	if errors.Is(err, ErrNotFound) {
		lookup.Status = sourcify.Unverified
		return lookup, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("fetching %s from Etherscan: %w", address, err)
	}
	lookup.Status = sourcify.Verified
	source := lookup.Source
	source.Contract, source.Compiler, source.SimilarMatch = contract.Name, contract.Compiler, contract.SimilarMatch
	return lookup, contract, nil
}

// snippet returns the start of a response body, for an error message, which
// quotes it since it isn't trusted.
func snippet(body []byte) string {
	const limit = 300
	if len(body) > limit {
		body = body[:limit]
	}
	return string(bytes.TrimSpace(body))
}
