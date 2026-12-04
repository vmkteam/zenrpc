package zenrpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/vmkteam/zenrpc/v2"
	"github.com/vmkteam/zenrpc/v2/smd"
	"github.com/vmkteam/zenrpc/v2/testdata"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- Setup & helpers ---

var (
	testRPC     = zenrpc.NewServer(zenrpc.Options{BatchMaxLen: 5, AllowCORS: true})
	keyRPC      = zenrpc.NewServer(zenrpc.Options{AllowCORS: true})
	logRequests = false
)

// keyEcho is a service which returns idempotency key from the context of the method.
type keyEcho struct{}

func (keyEcho) Invoke(ctx context.Context, _ string, _ json.RawMessage) zenrpc.Response {
	var r zenrpc.Response
	r.Set(zenrpc.IdempotencyKeyFromContext(ctx))

	return r
}

func (keyEcho) SMD() smd.ServiceInfo {
	return smd.ServiceInfo{}
}

func TestMain(m *testing.M) {
	keyRPC.Register("key", keyEcho{})
	testRPC.Register("arith", &testdata.ArithService{})
	testRPC.Register("", &testdata.ArithService{})

	if logRequests {
		testRPC.Use(zenrpc.Logger(log.New(os.Stderr, "", log.LstdFlags)))
	}

	result := m.Run()
	os.Exit(result)
}

// doRPC calls srv.Do and unmarshals the response into zenrpc.Response.
func doRPC(t *testing.T, srv *zenrpc.Server, req string) zenrpc.Response {
	t.Helper()

	b, err := srv.Do(context.Background(), []byte(req))
	require.NoError(t, err, "Do() error")

	var r zenrpc.Response
	require.NoError(t, json.Unmarshal(b, &r), "Unmarshal response, raw: %s", b)

	return r
}

// doRPCRaw calls srv.Do and unmarshals the response into a raw JSON map,
// useful for testing presence/absence of specific JSON keys.
func doRPCRaw(t *testing.T, srv *zenrpc.Server, req string) map[string]json.RawMessage {
	t.Helper()

	b, err := srv.Do(context.Background(), []byte(req))
	require.NoError(t, err, "Do() error")

	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(b, &m), "Unmarshal raw response, raw: %s", b)

	return m
}

// buildBatchRequest builds a JSON-RPC 2.0 batch request with n multiply calls.
func buildBatchRequest(n int) []byte {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i := range n {
		if i > 0 {
			buf.WriteByte(',')
		}
		fmt.Fprintf(&buf, `{"jsonrpc":"2.0","method":"arith.multiply","params":{"a":%d,"b":2},"id":%d}`, i+1, i)
	}
	buf.WriteByte(']')
	return buf.Bytes()
}

// --- SMD ---

func TestServer_SMD(t *testing.T) {
	r := testRPC.SMD()
	b, err := json.Marshal(r)
	require.NoError(t, err)
	assert.Contains(t, string(b), "default")
}

func TestServer_SmdGenerate(t *testing.T) {
	rpc := zenrpc.NewServer(zenrpc.Options{})
	rpc.Register("phonebook", testdata.PhoneBook{DB: testdata.People})
	rpc.Register("arith", testdata.ArithService{})
	rpc.Register("printer", testdata.PrintService{})
	rpc.Register("", testdata.ArithService{})

	b, err := json.MarshalIndent(rpc.SMD(), "", "  ")
	require.NoError(t, err)

	testData, err := os.ReadFile("./testdata/testdata/arithsrv-smd.json")
	require.NoError(t, err, "open test data file")

	assert.Equal(t, string(testData), string(b), "bad zenrpc output")
}

// --- Server unit tests ---

func TestNewServer_Defaults(t *testing.T) {
	srv := zenrpc.NewServer(zenrpc.Options{})
	srv.Register("arith", &testdata.ArithService{})

	t.Run("BatchMaxLen10OK", func(t *testing.T) {
		resp, err := srv.Do(context.Background(), buildBatchRequest(10))
		require.NoError(t, err)

		var results []zenrpc.Response
		require.NoError(t, json.Unmarshal(resp, &results))
		assert.Len(t, results, 10)
	})

	t.Run("BatchMaxLen11Fail", func(t *testing.T) {
		r := doRPC(t, srv, string(buildBatchRequest(11)))
		require.NotNil(t, r.Error)
		assert.Equal(t, zenrpc.InvalidRequest, r.Error.Code)
	})

	t.Run("DefaultTargetURL", func(t *testing.T) {
		srv := zenrpc.NewServer(zenrpc.Options{})
		assert.Equal(t, "/", srv.SMD().Target)
	})

	t.Run("CustomTargetURL", func(t *testing.T) {
		srv := zenrpc.NewServer(zenrpc.Options{TargetURL: "/custom"})
		assert.Equal(t, "/custom", srv.SMD().Target)
	})
}

func TestServer_RegisterAll(t *testing.T) {
	srv := zenrpc.NewServer(zenrpc.Options{})
	srv.RegisterAll(map[string]zenrpc.Invoker{
		"arith": &testdata.ArithService{},
	})

	r := doRPC(t, srv, `{"jsonrpc":"2.0","method":"arith.pi","id":1}`)
	assert.Nil(t, r.Error)
	assert.NotNil(t, r.Result)
}

func TestServer_RegisterOverwrite(t *testing.T) {
	srv := zenrpc.NewServer(zenrpc.Options{})
	srv.Register("svc", &testdata.ArithService{})

	// Verify ArithService method works before overwrite.
	r := doRPC(t, srv, `{"jsonrpc":"2.0","method":"svc.pi","id":1}`)
	assert.Nil(t, r.Error)
	assert.NotNil(t, r.Result)

	// Overwrite with PrintService — ArithService methods should no longer be available.
	srv.Register("svc", &testdata.PrintService{})

	r = doRPC(t, srv, `{"jsonrpc":"2.0","method":"svc.pi","id":2}`)
	require.NotNil(t, r.Error, "old service method should not be available after overwrite")
	assert.Equal(t, zenrpc.MethodNotFound, r.Error.Code)
}

func TestIsArray_Whitespace(t *testing.T) {
	tests := []struct {
		name string
		msg  string
		want bool
	}{
		{"array", `[1]`, true},
		{"object", `{"a":1}`, false},
		{"space_before_array", " [1]", true},
		{"tab_before_array", "\t[1]", true},
		{"newline_before_array", "\n[1]", true},
		{"crlf_before_array", "\r\n[1]", true},
		{"space_before_object", " {\"a\":1}", false},
		{"tab_before_object", "\t{\"a\":1}", false},
		{"newline_before_object", "\n{\"a\":1}", false},
		{"empty", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, zenrpc.IsArray(json.RawMessage(tt.msg)))
		})
	}
}

func TestConvertToObject_EdgeCases(t *testing.T) {
	t.Run("TooManyParams", func(t *testing.T) {
		keys := []string{"a"}
		params := json.RawMessage(`[1,2]`)
		_, err := zenrpc.ConvertToObject(keys, params)
		assert.Error(t, err)
	})

	t.Run("FewerParams", func(t *testing.T) {
		keys := []string{"a", "b", "c"}
		params := json.RawMessage(`[1]`)
		result, err := zenrpc.ConvertToObject(keys, params)
		require.NoError(t, err)
		assert.JSONEq(t, `{"a":1}`, string(result))
	})

	t.Run("InvalidJSON", func(t *testing.T) {
		keys := []string{"a"}
		params := json.RawMessage(`not json`)
		_, err := zenrpc.ConvertToObject(keys, params)
		assert.Error(t, err)
	})

	t.Run("EmptyArray", func(t *testing.T) {
		keys := []string{"a", "b"}
		params := json.RawMessage(`[]`)
		result, err := zenrpc.ConvertToObject(keys, params)
		require.NoError(t, err)
		assert.JSONEq(t, `{}`, string(result))
	})
}

func TestContextFunctions(t *testing.T) {
	t.Run("EmptyContext", func(t *testing.T) {
		ctx := context.Background()

		_, ok := zenrpc.RequestFromContext(ctx)
		assert.False(t, ok)

		assert.Empty(t, zenrpc.NamespaceFromContext(ctx))
		assert.Nil(t, zenrpc.IDFromContext(ctx))
		assert.Nil(t, zenrpc.BatchMethodsFromContext(ctx))
		assert.Empty(t, zenrpc.IdempotencyKeyFromContext(ctx))
	})

	t.Run("IdempotencyKeyRoundTrip", func(t *testing.T) {
		ctx := zenrpc.NewIdempotencyKeyContext(context.Background(), "11111111-1111-4111-8111-111111111111")
		assert.Equal(t, "11111111-1111-4111-8111-111111111111", zenrpc.IdempotencyKeyFromContext(ctx))
	})

	t.Run("RequestRoundTrip", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		ctx := zenrpc.NewRequestContext(context.Background(), req)

		got, ok := zenrpc.RequestFromContext(ctx)
		require.True(t, ok)
		assert.Equal(t, req, got)
	})
}

// --- JSON-RPC 2.0 spec compliance ---

func TestDo_IDFormats(t *testing.T) {
	tests := []struct {
		name string
		id   string
	}{
		{"string", `"42"`},
		{"negative", "-1"},
		{"fractional", "1.5"},
		{"large", "999999"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := fmt.Sprintf(`{"jsonrpc":"2.0","method":"arith.pi","id":%s}`, tt.id)
			r := doRPC(t, testRPC, req)
			assert.JSONEq(t, tt.id, string(*r.ID))
			assert.NotNil(t, r.Result, "result should be present")
		})
	}
}

// TestDo_NotificationNullID verifies that "id":null is treated as a notification
// (no response body). Go json.Unmarshal sets *json.RawMessage to nil for JSON null.
func TestDo_NotificationNullID(t *testing.T) {
	resp, err := testRPC.Do(context.Background(), []byte(`{"jsonrpc":"2.0","method":"arith.pi","id":null}`))
	require.NoError(t, err)
	assert.Equal(t, "null", string(resp))
}

func TestDo_Version(t *testing.T) {
	tests := []struct {
		name string
		req  string
	}{
		{"version_1.0", `{"jsonrpc":"1.0","method":"arith.pi","id":1}`},
		{"version_absent", `{"method":"arith.pi","id":1}`},
		{"version_empty", `{"jsonrpc":"","method":"arith.pi","id":1}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := doRPC(t, testRPC, tt.req)
			require.NotNil(t, r.Error, "expected error response")
			assert.Equal(t, zenrpc.InvalidRequest, r.Error.Code)
		})
	}
}

func TestDo_RpcDotReserved(t *testing.T) {
	r := doRPC(t, testRPC, `{"jsonrpc":"2.0","method":"rpc.discover","id":1}`)
	require.NotNil(t, r.Error)
	assert.Equal(t, zenrpc.MethodNotFound, r.Error.Code)
}

func TestDo_ParamsEdgeCases(t *testing.T) {
	tests := []struct {
		name string
		req  string
	}{
		{"params_null", `{"jsonrpc":"2.0","method":"arith.pi","params":null,"id":1}`},
		{"params_empty_object", `{"jsonrpc":"2.0","method":"arith.pi","params":{},"id":1}`},
		{"params_empty_array", `{"jsonrpc":"2.0","method":"arith.pi","params":[],"id":1}`},
		{"params_omitted", `{"jsonrpc":"2.0","method":"arith.pi","id":1}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := doRPC(t, testRPC, tt.req)
			assert.Nil(t, r.Error, "expected success")
			assert.NotNil(t, r.Result)
		})
	}
}

func TestDo_BatchEdgeCases(t *testing.T) {
	t.Run("empty_array", func(t *testing.T) {
		// [] → single InvalidRequest (spec: "not an Array with at least one value")
		r := doRPC(t, testRPC, `[]`)
		require.NotNil(t, r.Error)
		assert.Equal(t, zenrpc.InvalidRequest, r.Error.Code)
	})

	t.Run("non_object_element", func(t *testing.T) {
		// [1] → ParseError; Go cannot unmarshal the integer 1 into a Request struct,
		// so the entire batch fails to parse (deviation from spec which expects per-element InvalidRequest).
		r := doRPC(t, testRPC, `[1]`)
		require.NotNil(t, r.Error)
		assert.Equal(t, zenrpc.ParseError, r.Error.Code)
	})

	t.Run("single_element_batch", func(t *testing.T) {
		// Batch with one element must return an array with one response, not a bare object.
		resp, err := testRPC.Do(context.Background(), []byte(`[{"jsonrpc":"2.0","method":"arith.pi","id":1}]`))
		require.NoError(t, err)

		var results []zenrpc.Response
		require.NoError(t, json.Unmarshal(resp, &results), "response must be a JSON array")
		require.Len(t, results, 1)
		assert.Nil(t, results[0].Error)
		assert.NotNil(t, results[0].Result)
	})
}

func TestDo_ResponseStructure(t *testing.T) {
	t.Run("SuccessHasResultNoError", func(t *testing.T) {
		m := doRPCRaw(t, testRPC, `{"jsonrpc":"2.0","method":"arith.pi","id":1}`)
		assert.Contains(t, m, "result")
		assert.NotContains(t, m, "error")
		assert.Equal(t, `"2.0"`, string(m["jsonrpc"]))
	})

	t.Run("ErrorHasErrorNoResult", func(t *testing.T) {
		m := doRPCRaw(t, testRPC, `{"jsonrpc":"2.0","method":"arith.checkerror","params":{"isErr":true},"id":1}`)
		assert.Contains(t, m, "error")
		assert.NotContains(t, m, "result")
		assert.Equal(t, `"2.0"`, string(m["jsonrpc"]))
	})

	t.Run("NullResultPresent", func(t *testing.T) {
		// checkerror with isErr=false returns nil error → result:null, no error field.
		m := doRPCRaw(t, testRPC, `{"jsonrpc":"2.0","method":"arith.checkerror","params":{"isErr":false},"id":1}`)
		assert.Contains(t, m, "result", `"result" must be present even when null`)
		assert.NotContains(t, m, "error")
		assert.Equal(t, "null", string(m["result"]))
	})

	t.Run("AlwaysHasVersion", func(t *testing.T) {
		// Even error responses must have jsonrpc:"2.0".
		m := doRPCRaw(t, testRPC, `{"jsonrpc":"2.0","method":"nonexistent.method","id":1}`)
		assert.Equal(t, `"2.0"`, string(m["jsonrpc"]))
	})

	t.Run("ParseErrorHasNullID", func(t *testing.T) {
		m := doRPCRaw(t, testRPC, `{invalid json`)
		assert.Contains(t, m, "id")
		assert.Equal(t, "null", string(m["id"]))
	})
}

// --- Concurrency ---

func TestDo_Parallel(t *testing.T) {
	t.Parallel()
	const n = 100

	for i := range n {
		a := i + 1
		t.Run(fmt.Sprintf("g%d", i), func(t *testing.T) {
			t.Parallel()

			req := fmt.Sprintf(`{"jsonrpc":"2.0","method":"arith.multiply","params":{"a":%d,"b":2},"id":%d}`, a, a)
			r := doRPC(t, testRPC, req)

			var result int
			require.NoError(t, json.Unmarshal(*r.Result, &result))
			assert.Equal(t, a*2, result)
		})
	}
}

func TestDo_BatchParallel(t *testing.T) {
	t.Parallel()
	const n = 50

	for i := range n {
		t.Run(fmt.Sprintf("g%d", i), func(t *testing.T) {
			t.Parallel()

			resp, err := testRPC.Do(context.Background(), buildBatchRequest(2))
			require.NoError(t, err)

			var results []zenrpc.Response
			require.NoError(t, json.Unmarshal(resp, &results))
			assert.Len(t, results, 2)
		})
	}
}

func TestDo_IdempotencyKey(t *testing.T) {
	const (
		k1 = "11111111-1111-4111-8111-111111111111"
		k2 = "22222222-2222-4222-8222-222222222222"
	)

	do := func(t *testing.T, req string) string {
		t.Helper()

		resp, err := keyRPC.Do(context.Background(), []byte(req))
		require.NoError(t, err)

		return string(resp)
	}

	t.Run("request without key", func(t *testing.T) {
		assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,"result":""}`, do(t, `{"jsonrpc":"2.0","method":"key.echo","id":1}`))
	})

	t.Run("key reaches the method", func(t *testing.T) {
		tests := []struct {
			name string
			key  string
		}{
			{"lower case", "0b7e5c3a-2f4d-4c1e-9a8b-1d2e3f4a5b6c"},
			{"upper case is kept as is", "0B7E5C3A-2F4D-4C1E-9A8B-1D2E3F4A5B6C"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				req := fmt.Sprintf(`{"jsonrpc":"2.0","method":"key.echo","id":1,"idempotencyKey":%q}`, tt.key)
				assert.JSONEq(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%q}`, tt.key), do(t, req))
			})
		}
	})

	t.Run("empty key equals no key", func(t *testing.T) {
		for _, value := range []string{`""`, `null`} {
			t.Run(value, func(t *testing.T) {
				req := fmt.Sprintf(`{"jsonrpc":"2.0","method":"key.echo","id":1,"idempotencyKey":%s}`, value)
				assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,"result":""}`, do(t, req))
			})
		}
	})

	t.Run("key is not a non-nil UUID", func(t *testing.T) {
		tests := []struct {
			name string
			key  string
		}{
			{"nil UUID would merge all actions of a client", "00000000-0000-0000-0000-000000000000"},
			{"short", "abc"},
			{"32 hex without hyphens", "0b7e5c3a2f4d4c1e9a8b1d2e3f4a5b6c"},
			{"37 chars", "0b7e5c3a-2f4d-4c1e-9a8b-1d2e3f4a5b6c0"},
			{"not hex", "0b7e5c3a-2f4d-4c1e-9a8b-1d2e3f4a5b6g"},
			{"misplaced hyphen", "0b7e5c3a2-f4d-4c1e-9a8b-1d2e3f4a5b6c"},
			{"braces", "{0b7e5c3a-2f4d-4c1e-9a8b-1d2e3f4a5b6c}"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				req := fmt.Sprintf(`{"jsonrpc":"2.0","method":"key.echo","id":7,"idempotencyKey":%q}`, tt.key)
				assert.JSONEq(t,
					`{"jsonrpc":"2.0","id":7,"error":{"code":-32600,"message":"Invalid Request","data":"idempotencyKey must be a non-nil UUID"}}`,
					do(t, req))
			})
		}
	})

	t.Run("HideErrorDataField hides details of invalid key", func(t *testing.T) {
		srv := zenrpc.NewServer(zenrpc.Options{HideErrorDataField: true})
		srv.Register("key", keyEcho{})

		resp, err := srv.Do(context.Background(), []byte(`{"jsonrpc":"2.0","method":"key.echo","id":7,"idempotencyKey":"abc"}`))
		require.NoError(t, err)
		assert.JSONEq(t, `{"jsonrpc":"2.0","id":7,"error":{"code":-32600,"message":"Invalid Request"}}`, string(resp))
	})

	t.Run("key is not a string", func(t *testing.T) {
		assert.JSONEq(t,
			`{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"Parse error"}}`,
			do(t, `{"jsonrpc":"2.0","method":"key.echo","id":1,"idempotencyKey":123}`))
	})

	t.Run("every call of a batch gets its own key", func(t *testing.T) {
		req := fmt.Sprintf(`[
			{"jsonrpc":"2.0","method":"key.echo","id":1,"idempotencyKey":%q},
			{"jsonrpc":"2.0","method":"key.echo","id":2,"idempotencyKey":%q},
			{"jsonrpc":"2.0","method":"key.echo","id":3},
			{"jsonrpc":"2.0","method":"key.echo","id":4,"idempotencyKey":%q}]`, k1, k2, k1)

		assert.ElementsMatch(t, []string{
			`{"jsonrpc":"2.0","id":1,"result":"` + k1 + `"}`,
			`{"jsonrpc":"2.0","id":2,"result":"` + k2 + `"}`,
			`{"jsonrpc":"2.0","id":3,"result":""}`,
			`{"jsonrpc":"2.0","id":4,"result":"` + k1 + `"}`,
		}, batchResponses(t, do(t, req)))
	})

	t.Run("invalid key fails only its call of a batch", func(t *testing.T) {
		req := fmt.Sprintf(`[
			{"jsonrpc":"2.0","method":"key.echo","id":1,"idempotencyKey":"abc"},
			{"jsonrpc":"2.0","method":"key.echo","id":2,"idempotencyKey":%q}]`, k1)

		assert.ElementsMatch(t, []string{
			`{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"Invalid Request","data":"idempotencyKey must be a non-nil UUID"}}`,
			`{"jsonrpc":"2.0","id":2,"result":"` + k1 + `"}`,
		}, batchResponses(t, do(t, req)))
	})
}

// batchResponses splits a batch response into compact JSON of single responses.
func batchResponses(t *testing.T, resp string) []string {
	t.Helper()

	var raw []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(resp), &raw), "raw: %s", resp)

	res := make([]string, 0, len(raw))
	for _, r := range raw {
		res = append(res, string(r))
	}

	return res
}

func TestDo_ContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	// Server must handle a cancelled context without panic and return valid JSON-RPC.
	resp, err := testRPC.Do(ctx, []byte(`{"jsonrpc":"2.0","method":"arith.pi","id":1}`))
	require.NoError(t, err)

	var r zenrpc.Response
	require.NoError(t, json.Unmarshal(resp, &r))
	assert.Equal(t, zenrpc.Version, r.Version)
}
