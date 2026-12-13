package restream

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/shaunschembri/restreamer/pkg/restream/provider"
	"github.com/shaunschembri/restreamer/pkg/restream/request"
)

const (
	invalidIVLength    = "invalid AES-128 IV length"
	shortTestKey       = "short"
	testDecrypterInfo  = "AES128"
	requestFailedError = "request failed"
	testKeyPath        = "/key"
	invalidKeyPath     = "/bad-key"
)

const testAESKey = "a 16-byte secret"

func newStreamTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return server
}

func encryptTestBlocks(t *testing.T, plain []byte, key string, initialVector []byte) []byte {
	t.Helper()

	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		t.Fatal(err)
	}

	output := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, initialVector).CryptBlocks(output, plain)

	return output
}

var aes128InitCases = []struct {
	name      string
	iv        string
	key       string
	lastByte  byte
	wantError string
}{
	{
		name:     "short lowercase prefixed IV",
		iv:       "0xf",
		key:      testAESKey,
		lastByte: 15,
	},
	{
		name:     "uppercase prefix",
		iv:       "0XAB",
		key:      testAESKey,
		lastByte: 171,
	},
	{
		name:     "full width IV",
		iv:       "000000000000000000000000000000ff",
		key:      testAESKey,
		lastByte: 255,
	},
	{
		name: "unprefixed zero",
		iv:   "0",
		key:  testAESKey,
	},
	{
		name:      "empty IV",
		key:       testAESKey,
		wantError: invalidIVLength,
	},
	{
		name:      "prefix only",
		iv:        "0x",
		key:       testAESKey,
		wantError: invalidIVLength,
	},
	{
		name:      "oversized IV",
		iv:        strings.Repeat("1", 33),
		key:       testAESKey,
		wantError: invalidIVLength,
	},
	{
		name:      "malformed hex",
		iv:        "0xgg",
		key:       testAESKey,
		wantError: "cannot decode IV",
	},
	{
		name:      "invalid cached key",
		iv:        "0",
		key:       shortTestKey,
		wantError: "cannot create new AES cipher",
	},
}

func TestAES128Init(t *testing.T) {
	t.Parallel()

	for _, testCase := range aes128InitCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			decrypter := &aes128{iv: testCase.iv, key: []byte(testCase.key)}
			err := decrypter.init(t.Context())
			checkStreamError(t, err, testCase.wantError, nil)

			if testCase.wantError != "" {
				return
			}

			iv := make([]byte, aes.BlockSize)
			iv[len(iv)-1] = testCase.lastByte
			plain := []byte("exactly 16 bytes")
			encrypted := encryptTestBlocks(t, plain, testAESKey, iv)
			got, err := decrypter.decrypt(encrypted)
			require.NoError(t, err)
			require.Equal(t, plain, got)
			require.Equal(t, testDecrypterInfo, decrypter.info())
		})
	}
}

func TestAES128Decrypt(t *testing.T) {
	t.Parallel()

	const (
		ciphertext = "7649abac8119b246cee98e9b12e9197d5086cb9b507219ee95db113a917678b2"
		plaintext  = "6bc1bee22e409f96e93d7e117393172aae2d8a571e03ac9c9eb76fac45af8e51"
	)

	tests := []struct {
		name      string
		chunks    []string
		want      string
		wantError string
	}{
		{
			name:   "multiple blocks",
			chunks: []string{ciphertext},
			want:   plaintext,
		},
		{
			name:   "CBC chaining across calls",
			chunks: []string{ciphertext[:32], ciphertext[32:]},
			want:   plaintext,
		},
		{
			name:   "empty input",
			chunks: []string{""},
		},
		{
			name:      "misaligned block",
			chunks:    []string{ciphertext[:30]},
			wantError: "payload size is not a multiple",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			key, err := hex.DecodeString("2b7e151628aed2a6abf7158809cf4f3c")
			require.NoError(t, err)

			decrypter := &aes128{iv: "000102030405060708090a0b0c0d0e0f", key: key}
			require.NoError(t, decrypter.init(t.Context()))

			var got []byte

			for _, chunk := range testCase.chunks {
				input, err := hex.DecodeString(chunk)
				require.NoError(t, err)

				output, err := decrypter.decrypt(input)
				checkStreamError(t, err, testCase.wantError, nil)

				got = append(got, output...)
			}

			require.Equal(t, testCase.want, hex.EncodeToString(got))
		})
	}
}

var aes128FetchKeyCases = []struct {
	name      string
	body      string
	status    int
	truncated bool
	canceled  bool
	wantError string
	cause     error
}{
	{
		name: "exact raw binary length",
		body: "\x00\x01" + testAESKey[:14],
	},
	{
		name:      "empty",
		wantError: "got 0",
	},
	{
		name:      "too short",
		body:      testAESKey[:15],
		wantError: "got 15",
	},
	{
		name:      "too long",
		body:      testAESKey + "x",
		wantError: "got 17",
	},
	{
		name:      "capped read for oversized body",
		body:      strings.Repeat("a", 100),
		wantError: "got 17",
	},
	{
		name:      "HTTP failure",
		status:    http.StatusForbidden,
		wantError: requestFailedError,
	},
	{
		name:      "body read failure",
		body:      shortTestKey,
		truncated: true,
		wantError: "cannot read key",
		cause:     io.ErrUnexpectedEOF,
	},
	{
		name:      "canceled",
		canceled:  true,
		wantError: requestFailedError,
		cause:     context.Canceled,
	},
}

func TestAES128FetchKey(t *testing.T) {
	t.Parallel()

	for _, testCase := range aes128FetchKeyCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			server := newStreamTestServer(t, func(writer http.ResponseWriter, req *http.Request) {
				if req.Header.Get("User-Agent") != "key-agent" {
					t.Errorf("key request User-Agent = %q", req.Header.Get("User-Agent"))
				}

				if testCase.truncated {
					writer.Header().Set("Content-Length", "16")
				}

				if testCase.status != 0 {
					writer.WriteHeader(testCase.status)
				}

				_, _ = io.WriteString(writer, testCase.body)
			})

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if testCase.canceled {
				cancel()
			}

			dec := &aes128{keyURL: server.URL, request: request.New("key-agent")}
			got, err := dec.fetchKey(ctx)
			checkStreamError(t, err, testCase.wantError, testCase.cause)

			if testCase.wantError == "" {
				require.Equal(t, testCase.body, string(got))

				return
			}

			require.Nil(t, got)
		})
	}
}

const aes128TestMethod = "AES-128"

var (
	initialEncryptedSegment = provider.Segment{KeyMethod: aes128TestMethod, KeyURL: testKeyPath, IV: "1"}
	plainTestSegment        = provider.Segment{KeyMethod: "NONE"}
)

var prepareDecrypterCases = []struct {
	name      string
	segments  []provider.Segment
	wantCalls int32
	wantInfo  string
	wantError string
}{
	{
		name: "initial key and reuse with fresh IV",
		segments: []provider.Segment{initialEncryptedSegment, {
			KeyMethod: aes128TestMethod,
			KeyURL:    testKeyPath,
			IV:        "2",
		}},
		wantCalls: 1,
		wantInfo:  testDecrypterInfo,
	},
	{
		name: "same URI rotation refetches key",
		segments: []provider.Segment{initialEncryptedSegment, {
			KeyMethod:  aes128TestMethod,
			KeyURL:     testKeyPath,
			IV:         "2",
			KeyChanged: true,
		}},
		wantCalls: 2,
		wantInfo:  testDecrypterInfo,
	},
	{
		name: "different URI refetches key",
		segments: []provider.Segment{initialEncryptedSegment, {
			KeyMethod: aes128TestMethod,
			KeyURL:    "/other",
			IV:        "1",
		}},
		wantCalls: 2,
		wantInfo:  testDecrypterInfo,
	},
	{
		name:      "clear segment clears cached key",
		segments:  []provider.Segment{initialEncryptedSegment, plainTestSegment},
		wantCalls: 1,
	},
	{
		name:      "encrypted segment after clear refetches key",
		segments:  []provider.Segment{initialEncryptedSegment, plainTestSegment, initialEncryptedSegment},
		wantCalls: 2,
		wantInfo:  testDecrypterInfo,
	},
	{
		name: "unsupported method",
		segments: []provider.Segment{{
			KeyMethod: "SAMPLE-AES",
		}},
		wantError: "key method SAMPLE-AES is not supported",
	},
	{
		name:      "missing method",
		segments:  []provider.Segment{{}},
		wantError: "is not supported",
	},
	{
		name: "invalid IV after key fetch",
		segments: []provider.Segment{{
			KeyMethod: aes128TestMethod,
			KeyURL:    testKeyPath,
			IV:        "zz",
		}},
		wantCalls: 1,
		wantError: "error initiating decrypter AES128",
	},
	{
		name: "invalid key response",
		segments: []provider.Segment{{
			KeyMethod: aes128TestMethod,
			KeyURL:    invalidKeyPath,
			IV:        "1",
		}},
		wantCalls: 1,
		wantError: "must contain 16 bytes",
	},
	{
		name: "failed key rotation leaves prior decryptor",
		segments: []provider.Segment{initialEncryptedSegment, {
			KeyMethod: aes128TestMethod,
			KeyURL:    invalidKeyPath,
			IV:        "1",
		}},
		wantCalls: 2,
		wantInfo:  testDecrypterInfo,
		wantError: "must contain 16 bytes",
	},
}

func TestPrepareDecrypter(t *testing.T) {
	t.Parallel()

	for _, testCase := range prepareDecrypterCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32

			server := newStreamTestServer(t, func(writer http.ResponseWriter, req *http.Request) {
				calls.Add(1)

				key := testAESKey
				if req.URL.Path == invalidKeyPath {
					key = shortTestKey
				}

				_, _ = io.WriteString(writer, key)
			})
			stream := &session{Restream: Restream{UserAgent: "test"}}

			for segmentIndex, segment := range testCase.segments {
				if segment.KeyURL != "" {
					segment.KeyURL = server.URL + segment.KeyURL
				}

				err := stream.prepareDecrypter(t.Context(), segment)

				wantError := ""
				if segmentIndex == len(testCase.segments)-1 {
					wantError = testCase.wantError
				}

				checkStreamError(t, err, wantError, nil)

				if err == nil && segment.KeyMethod == aes128TestMethod {
					checkDecrypterIV(t, stream, segment.IV)
				}
			}

			require.Equal(t, testCase.wantCalls, calls.Load())
			require.Equal(t, testCase.wantInfo, stream.decrypterInfo)

			if testCase.wantInfo == "" {
				require.Nil(t, stream.decrypter)
				require.Nil(t, stream.key)
				require.Empty(t, stream.keyURL)
			}
		})
	}
}

func checkDecrypterIV(t *testing.T, stream *session, ivText string) {
	t.Helper()

	iv := make([]byte, aes.BlockSize)
	iv[len(iv)-1] = ivText[0] - '0'
	plain := []byte("exactly 16 bytes")

	got, err := stream.decrypter.decrypt(encryptTestBlocks(t, plain, testAESKey, iv))
	require.NoError(t, err)
	require.Equal(t, plain, got)
}

func checkStreamError(t *testing.T, err error, text string, cause error) {
	t.Helper()

	if text == "" && cause == nil {
		require.NoError(t, err)

		return
	}

	if text != "" {
		require.ErrorContains(t, err, text)
	}

	if cause != nil {
		require.ErrorIs(t, err, cause)
	}
}
