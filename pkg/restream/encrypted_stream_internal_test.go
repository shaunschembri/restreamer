package restream

import (
	"bytes"
	"crypto/aes"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	encryptedPlaylistHeader = "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:42\n" +
		"#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\n#EXTINF:1,\nfirst.ts\n"
	secondSegmentLine = "#EXTINF:1,\nsecond.ts\n#EXT-X-ENDLIST\n"
	rotatedTestKey    = "other key bytes!"
)

var encryptedStreamCases = []struct {
	name      string
	secondTag string
	secondKey string
	secondIV  byte
	wantCalls int32
}{
	{
		name:      "sequence-derived IVs and cached key",
		secondKey: testAESKey,
		secondIV:  43,
		wantCalls: 1,
	},
	{
		name:      "same-URI rotation and explicit IV",
		secondTag: "#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\",IV=0x02\n",
		secondKey: rotatedTestKey,
		secondIV:  2,
		wantCalls: 2,
	},
	{
		name:      "encrypted then clear",
		secondTag: "#EXT-X-KEY:METHOD=NONE\n",
		wantCalls: 1,
	},
}

func TestStartEncryptedHLS(t *testing.T) {
	t.Parallel()

	for _, testCase := range encryptedStreamCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var keyCalls atomic.Int32

			bodies := encryptedFixtureBodies(t, testCase.secondTag, testCase.secondKey, testCase.secondIV)
			server := newStreamTestServer(t, func(writer http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/key.bin" {
					key := testAESKey
					if keyCalls.Add(1) > 1 {
						key = rotatedTestKey
					}

					_, _ = writer.Write([]byte(key))

					return
				}

				body, ok := bodies[req.URL.Path]
				if !ok {
					http.NotFound(writer, req)

					return
				}

				_, _ = writer.Write(body)
			})

			var output bytes.Buffer

			stream := Restream{Writer: &output, ReadBufferSize: 8}
			require.NoError(t, stream.Start(t.Context(), server.URL+"/encrypted.m3u8"))
			require.Equal(t, "one two", output.String())
			require.Equal(t, testCase.wantCalls, keyCalls.Load())
		})
	}
}

func encryptedFixtureBodies(t *testing.T, secondTag, secondKey string, secondIV byte) map[string][]byte {
	t.Helper()

	initialVector := make([]byte, aes.BlockSize)
	initialVector[len(initialVector)-1] = 42
	first := encryptTestBlocks(t, paddedTestPayload([]byte("one ")), testAESKey, initialVector)

	second := []byte("two")

	if secondKey != "" {
		initialVector[len(initialVector)-1] = secondIV
		second = encryptTestBlocks(t, paddedTestPayload(second), secondKey, initialVector)
	}

	return map[string][]byte{
		"/encrypted.m3u8": []byte(encryptedPlaylistHeader + secondTag + secondSegmentLine),
		"/first.ts":       first,
		"/second.ts":      second,
	}
}
