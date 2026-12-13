package restream

import (
	"bytes"
	"context"
	"crypto/aes"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	emptyCiphertextError = "encrypted segment is empty"
	invalidPaddingError  = "invalid PKCS#7 padding"
	writeContextError    = "context error"
	testSegmentPayload   = "payload"
)

func paddedTestPayload(plain []byte) []byte {
	padding := aes.BlockSize - len(plain)%aes.BlockSize

	return append(bytes.Clone(plain), bytes.Repeat([]byte{byte(padding)}, padding)...)
}

func TestUnpad(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		block     []byte
		want      []byte
		wantError string
	}{
		{
			name:  "one padding byte",
			block: paddedTestPayload(bytes.Repeat([]byte("a"), 15)),
			want:  bytes.Repeat([]byte("a"), 15),
		},
		{
			name:  "multiple padding bytes",
			block: paddedTestPayload([]byte(testMediaPayload)),
			want:  []byte(testMediaPayload),
		},
		{
			name:  "full padding block",
			block: paddedTestPayload(nil),
			want:  []byte{},
		},
		{
			name:      "empty block",
			wantError: emptyCiphertextError,
		},
		{
			name:      "wrong block length",
			block:     []byte{1},
			wantError: emptyCiphertextError,
		},
		{
			name:      "zero padding",
			block:     make([]byte, aes.BlockSize),
			wantError: invalidPaddingError,
		},
		{
			name:      "oversized padding",
			block:     bytes.Repeat([]byte{17}, aes.BlockSize),
			wantError: invalidPaddingError,
		},
		{
			name:      "inconsistent padding",
			block:     append(bytes.Repeat([]byte{1}, 15), 2),
			wantError: invalidPaddingError,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got, err := unpad(testCase.block)
			checkStreamError(t, err, testCase.wantError, nil)
			require.Equal(t, testCase.want, got)
		})
	}
}

var longTestPayload = bytes.Repeat([]byte("m"), decrypterBuffer+29)

var copySegmentCases = []struct {
	name       string
	payload    []byte
	encrypted  bool
	rawCipher  bool
	fragmented bool
	readerErr  error
	want       []byte
	wantError  string
	wantCause  error
}{
	{
		name: "empty plain input",
	},
	{
		name:    "plain short final read",
		payload: []byte(testMediaPayload),
		want:    []byte(testMediaPayload),
	},
	{
		name:    "plain multiple chunks",
		payload: longTestPayload,
		want:    longTestPayload,
	},
	{
		name:       "fragmented reader",
		payload:    []byte(testMediaPayload),
		fragmented: true,
		want:       []byte(testMediaPayload),
	},
	{
		name:      "plain read error before full chunk",
		payload:   []byte("partial"),
		readerErr: io.ErrClosedPipe,
		wantError: "error reading stream",
		wantCause: io.ErrClosedPipe,
	},
	{
		name:      "encrypted empty plaintext",
		encrypted: true,
	},
	{
		name:      "encrypted partial plaintext block",
		encrypted: true,
		payload:   []byte(testMediaPayload),
		want:      []byte(testMediaPayload),
	},
	{
		name:      "encrypted ciphertext ends on copy boundary",
		encrypted: true,
		payload:   longTestPayload[:decrypterBuffer-1],
		want:      longTestPayload[:decrypterBuffer-1],
	},
	{
		name:      "encrypted padding block after copy boundary",
		encrypted: true,
		payload:   longTestPayload[:decrypterBuffer],
		want:      longTestPayload[:decrypterBuffer],
	},
	{
		name:      "encrypted ciphertext crosses copy boundary",
		encrypted: true,
		payload:   longTestPayload,
		want:      longTestPayload,
	},
	{
		name:      "empty ciphertext",
		encrypted: true,
		rawCipher: true,
		wantError: emptyCiphertextError,
	},
	{
		name:      "misaligned ciphertext",
		encrypted: true,
		rawCipher: true,
		payload:   []byte("short"),
		wantError: "cannot decrypt: [AES128] payload size",
	},
	{
		name:      "invalid final padding",
		encrypted: true,
		payload:   make([]byte, aes.BlockSize),
		wantError: invalidPaddingError,
	},
}

func TestCopySegment(t *testing.T) {
	t.Parallel()

	for _, testCase := range copySegmentCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			stream := &session{}

			payload := testCase.payload
			if testCase.encrypted {
				decrypter := &aes128{iv: "0", key: []byte(testAESKey)}
				require.NoError(t, decrypter.init(t.Context()))
				stream.decrypter = decrypter
				payload = copyTestCiphertext(t, payload, testCase.rawCipher, testCase.wantError == "")
			}

			var reader io.Reader = bytes.NewReader(payload)
			if testCase.fragmented {
				reader = iotest.OneByteReader(reader)
			}

			if testCase.readerErr != nil {
				reader = io.MultiReader(reader, iotest.ErrReader(testCase.readerErr))
			}

			var output bytes.Buffer

			err := stream.copySegment(t.Context(), reader, &output)
			checkStreamError(t, err, testCase.wantError, testCase.wantCause)
			require.Equal(t, string(testCase.want), output.String())
			require.EqualValues(t, len(testCase.want), stream.streamedBytes)
		})
	}
}

func copyTestCiphertext(t *testing.T, payload []byte, raw, pad bool) []byte {
	t.Helper()

	if raw {
		return payload
	}

	if pad {
		payload = paddedTestPayload(payload)
	}

	return encryptTestBlocks(t, payload, testAESKey, make([]byte, aes.BlockSize))
}

var writePayloadCases = []struct {
	name      string
	payload   string
	canceled  bool
	accepted  int
	writeErr  error
	wantCalls int
	wantCause error
	wantError string
}{
	{
		name:      "whole write",
		payload:   testMediaPayload,
		accepted:  5,
		wantCalls: 1,
	},
	{
		name: "empty payload",
	},
	{
		name:      "canceled",
		payload:   testMediaPayload,
		canceled:  true,
		wantCause: context.Canceled,
		wantError: writeContextError,
	},
	{
		name:      "canceled empty payload",
		canceled:  true,
		wantCause: context.Canceled,
		wantError: writeContextError,
	},
	{
		name:      "short write",
		payload:   testMediaPayload,
		accepted:  2,
		wantCalls: 1,
		wantCause: io.ErrShortWrite,
	},
	{
		name:      "partial write with error",
		payload:   testMediaPayload,
		accepted:  2,
		writeErr:  io.ErrClosedPipe,
		wantCalls: 1,
		wantCause: io.ErrClosedPipe,
		wantError: streamWriteError,
	},
	{
		name:      "zero bytes with error",
		payload:   testMediaPayload,
		writeErr:  io.ErrClosedPipe,
		wantCalls: 1,
		wantCause: io.ErrClosedPipe,
		wantError: streamWriteError,
	},
}

func TestWritePayload(t *testing.T) {
	t.Parallel()

	for _, testCase := range writePayloadCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if testCase.canceled {
				cancel()
			}

			calls := 0
			stream := &session{streamedBytes: 10}
			writer := streamWriterFunc(func(payload []byte) (int, error) {
				calls++

				require.Equal(t, testCase.payload, string(payload))

				return testCase.accepted, testCase.writeErr
			})
			err := stream.writePayload(ctx, writer, []byte(testCase.payload))
			checkStreamError(t, err, testCase.wantError, testCase.wantCause)
			require.Equal(t, testCase.wantCalls, calls)
			require.EqualValues(t, 10+testCase.accepted, stream.streamedBytes)
		})
	}
}

var writeSegmentCases = []struct {
	name      string
	body      string
	status    int
	buffer    int
	truncated bool
	noWriter  bool
	wantError string
	wantCause error
}{
	{
		name:   "body fills buffer",
		body:   testSegmentPayload,
		buffer: 3,
	},
	{
		name:   "body shorter than buffer",
		body:   testSegmentPayload,
		buffer: 64,
	},
	{
		name:   "empty body",
		buffer: 8,
	},
	{
		name:      "request failure",
		status:    http.StatusNotFound,
		wantError: requestFailedError,
	},
	{
		name:      "nil output",
		body:      testSegmentPayload,
		noWriter:  true,
		wantError: "writer is nil",
	},
	{
		name:      "initial fill fails",
		body:      testSegmentPayload,
		buffer:    10,
		truncated: true,
		wantError: "error filling buffer",
		wantCause: io.ErrUnexpectedEOF,
	},
}

func TestWriteSegment(t *testing.T) {
	t.Parallel()

	for _, testCase := range writeSegmentCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			server := newStreamTestServer(t, func(writer http.ResponseWriter, req *http.Request) {
				assert.Equal(t, "segment-agent", req.Header.Get("User-Agent"))

				if testCase.truncated {
					writer.Header().Set("Content-Length", "20")
				}

				if testCase.status != 0 {
					writer.WriteHeader(testCase.status)
				}

				_, _ = io.WriteString(writer, testCase.body)
			})

			var output strings.Builder

			stream := &session{Restream: Restream{Writer: &output, UserAgent: "segment-agent", ReadBufferSize: testCase.buffer}}
			if testCase.noWriter {
				stream.Writer = nil
			}

			err := stream.writeSegment(t.Context(), server.URL)
			checkStreamError(t, err, testCase.wantError, testCase.wantCause)

			if testCase.wantError != "" {
				require.Empty(t, output.String())

				return
			}

			require.Equal(t, testCase.body, output.String())
			require.EqualValues(t, len(testCase.body), stream.streamedBytes)
		})
	}
}

var newStreamWriterCases = []struct {
	name      string
	cancel    bool
	accepted  int
	writeErr  error
	wantCalls int
	wantCause error
	wantError string
}{
	{
		name:      "delegates writes",
		accepted:  5,
		wantCalls: 1,
	},
	{
		name:      "passes short count through",
		accepted:  2,
		wantCalls: 1,
	},
	{
		name:      "wraps writer error and preserves count",
		accepted:  2,
		writeErr:  io.ErrClosedPipe,
		wantCalls: 1,
		wantError: "write error",
		wantCause: io.ErrClosedPipe,
	},
	{
		name:      "canceled before write",
		cancel:    true,
		wantError: writeContextError,
		wantCause: context.Canceled,
	},
}

func TestNewStreamWriter(t *testing.T) {
	t.Parallel()

	for _, testCase := range newStreamWriterCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if testCase.cancel {
				cancel()
			}

			calls := 0
			writer := NewStreamWriter(ctx, streamWriterFunc(func(payload []byte) (int, error) {
				calls++

				require.Equal(t, testMediaPayload, string(payload))

				return testCase.accepted, testCase.writeErr
			}))
			written, err := io.WriteString(writer, testMediaPayload)
			checkStreamError(t, err, testCase.wantError, testCase.wantCause)
			require.Equal(t, testCase.accepted, written)
			require.Equal(t, testCase.wantCalls, calls)
		})
	}
}
