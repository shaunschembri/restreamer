package restream

import (
	"bufio"
	"context"
	"crypto/aes"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/shaunschembri/restreamer/pkg/restream/provider"
	"github.com/shaunschembri/restreamer/pkg/restream/request"
)

const decrypterBuffer = 32768

func (r *session) getSegments(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case segment, ok := <-r.segments:
			if !ok {
				return
			}

			if err := r.prepareDecrypter(ctx, segment); err != nil {
				r.errors <- err

				return
			}

			if err := r.writeSegment(ctx, segment.URL); err != nil {
				r.errors <- err

				return
			}
		}
	}
}

func (r *session) prepareDecrypter(ctx context.Context, segment provider.Segment) error {
	switch segment.KeyMethod {
	case "AES-128":
		decryptor := &aes128{iv: segment.IV, keyURL: segment.KeyURL, request: request.New(r.UserAgent)}

		if r.keyURL == segment.KeyURL && !segment.KeyChanged {
			decryptor.key = r.key
		}

		if err := decryptor.init(ctx); err != nil {
			return fmt.Errorf("error initiating decrypter %s: %w", decryptor.info(), err)
		}

		r.keyURL, r.key = segment.KeyURL, decryptor.key
		r.decrypter = decryptor
	case "NONE":
		r.decrypter = nil
		r.keyURL, r.key = "", nil
	default:
		return fmt.Errorf("key method %s is not supported", segment.KeyMethod)
	}

	r.stateMu.Lock()

	r.decrypterInfo = ""

	if r.decrypter != nil {
		r.decrypterInfo = r.decrypter.info()
	}

	r.stateMu.Unlock()

	return nil
}

func (r *session) writeSegment(ctx context.Context, url string) error {
	request := request.New(r.UserAgent)

	response, err := request.Do(ctx, url)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer response.Body.Close()

	if r.Writer == nil {
		return errors.New("stopping streaming as writer is nil")
	}

	reader := bufio.NewReaderSize(response.Body, r.ReadBufferSize)
	startTime := time.Now()

	if _, err := reader.Peek(r.ReadBufferSize); err != nil {
		if !errors.Is(err, io.EOF) {
			return fmt.Errorf("error filling buffer: %w", err)
		}
	}

	r.stateMu.Lock()
	r.currentBandwidth = uint32(float64(reader.Buffered()*8) / time.Since(startTime).Seconds())
	r.stateMu.Unlock()

	return r.copySegment(ctx, reader, r.Writer)
}

func (r *session) copySegment(ctx context.Context, reader io.Reader, writer io.Writer) error {
	buffer := make([]byte, decrypterBuffer)

	var lastBlock []byte

	for {
		bytesRead, readErr := io.ReadFull(reader, buffer)
		if errors.Is(readErr, io.EOF) {
			break
		}

		if unexpectedReadError(readErr) {
			return fmt.Errorf("error reading stream: %w", readErr)
		}

		decryptedPayload, err := r.decrypt(buffer, bytesRead)
		if err != nil {
			return fmt.Errorf("cannot decrypt: %w", err)
		}

		if r.decrypter != nil {
			if err := r.writePayload(ctx, writer, lastBlock); err != nil {
				return err
			}

			lastBlock = append(lastBlock[:0], decryptedPayload[len(decryptedPayload)-aes.BlockSize:]...)
			decryptedPayload = decryptedPayload[:len(decryptedPayload)-aes.BlockSize]
		}

		if err := r.writePayload(ctx, writer, decryptedPayload); err != nil {
			return err
		}
	}

	if r.decrypter != nil {
		payload, err := unpad(lastBlock)
		if err != nil {
			return err
		}

		return r.writePayload(ctx, writer, payload)
	}

	return nil
}

func (r *session) writePayload(ctx context.Context, writer io.Writer, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context error: %w", err)
	}

	if len(payload) == 0 {
		return nil
	}

	written, err := writer.Write(payload)

	r.stateMu.Lock()
	r.streamedBytes += int64(written)
	r.stateMu.Unlock()

	if err != nil {
		return fmt.Errorf("error writing output: %w", err)
	}

	if written != len(payload) {
		return io.ErrShortWrite
	}

	return nil
}

func unexpectedReadError(err error) bool {
	return err != nil && !errors.Is(err, io.ErrUnexpectedEOF)
}

func unpad(block []byte) ([]byte, error) {
	if len(block) != aes.BlockSize {
		return nil, errors.New("encrypted segment is empty")
	}

	padding := int(block[len(block)-1])

	if padding == 0 || padding > aes.BlockSize {
		return nil, errors.New("invalid PKCS#7 padding")
	}

	for _, b := range block[len(block)-padding:] {
		if int(b) != padding {
			return nil, errors.New("invalid PKCS#7 padding")
		}
	}

	return block[:len(block)-padding], nil
}

func (r *session) decrypt(payload []byte, bytesRead int) ([]byte, error) {
	if r.decrypter != nil {
		decryptedPayload, err := r.decrypter.decrypt(payload[:bytesRead])
		if err != nil {
			return nil, fmt.Errorf("[%s] %w", r.decrypter.info(), err)
		}

		return decryptedPayload, nil
	}

	return payload[:bytesRead], nil
}

type streamWriterFunc func([]byte) (int, error)

func (write streamWriterFunc) Write(payload []byte) (int, error) {
	return write(payload)
}

// NewStreamWriter adapts a context and writer to io.Writer for existing callers.
// Cancellation is checked before each write; it cannot interrupt a blocked write.
func NewStreamWriter(ctx context.Context, writer io.Writer) io.Writer {
	return streamWriterFunc(func(payload []byte) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("context error: %w", err)
		}

		n, err := writer.Write(payload)
		if err != nil {
			return n, fmt.Errorf("write error: %w", err)
		}

		return n, nil
	})
}
