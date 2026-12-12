package restreamer

import (
	"context"
	"fmt"
	"io"

	"github.com/shaunschembri/restreamer/pkg/restream"
)

const mbMultiplier = 1048576

func (a *app) streamURL(streamID string) (string, bool) {
	streamURL, ok := a.config.GetStringMapString("streams")[streamID]

	return streamURL, ok
}

func (a *app) start(ctx context.Context, writer io.Writer, streamURL string) error {
	streamer := restream.Restream{
		Writer:         writer,
		MaxBandwidth:   uint32(a.config.GetFloat64("max-bandwidth") * mbMultiplier),
		ReadBufferSize: int(a.config.GetFloat64("read-buffer") * mbMultiplier),
	}
	if err := streamer.Start(ctx, streamURL); err != nil {
		return fmt.Errorf("restreamer error: %w", err)
	}

	return nil
}
