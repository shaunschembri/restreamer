package restream

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/shaunschembri/restreamer/pkg/restream/request"
)

type decrypter interface {
	decrypt(payload []byte) ([]byte, error)
	init(ctx context.Context) error
	info() string
}

type aes128 struct {
	iv      string
	keyURL  string
	request request.Request
	mode    cipher.BlockMode
	key     []byte
}

func (a *aes128) info() string {
	return "AES128"
}

func (a *aes128) init(ctx context.Context) error {
	if len(a.key) == 0 {
		key, err := a.fetchKey(ctx)
		if err != nil {
			return err
		}

		a.key = key
	}

	block, err := aes.NewCipher(a.key)
	if err != nil {
		return fmt.Errorf("cannot create new AES cipher: %w", err)
	}

	ivText := strings.TrimPrefix(strings.TrimPrefix(a.iv, "0x"), "0X")

	if len(ivText) == 0 || len(ivText) > 32 {
		return fmt.Errorf("invalid AES-128 IV length %d", len(ivText))
	}

	iv, err := hex.DecodeString(fmt.Sprintf("%032s", ivText))
	if err != nil {
		return fmt.Errorf("cannot decode IV %q: %w", a.iv, err)
	}

	a.mode = cipher.NewCBCDecrypter(block, iv)

	return nil
}

func (a *aes128) fetchKey(ctx context.Context) ([]byte, error) {
	keyFileResponse, err := a.request.Do(ctx, a.keyURL)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer keyFileResponse.Body.Close()

	key, err := io.ReadAll(io.LimitReader(keyFileResponse.Body, 17))
	if err != nil {
		return nil, fmt.Errorf("cannot read key from %s: %w", a.keyURL, err)
	}

	if len(key) != 16 {
		return nil, fmt.Errorf("AES-128 key must contain 16 bytes, got %d", len(key))
	}

	return key, nil
}

func (a *aes128) decrypt(payload []byte) ([]byte, error) {
	payloadSize := len(payload)

	if payloadSize%aes.BlockSize != 0 {
		return nil, fmt.Errorf("payload size is not a multiple of %d", aes.BlockSize)
	}

	a.mode.CryptBlocks(payload, payload)

	return payload, nil
}
