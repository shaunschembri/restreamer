package restream

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/grafov/m3u8"

	"github.com/shaunschembri/restreamer/pkg/restream/provider"
	"github.com/shaunschembri/restreamer/pkg/restream/provider/hls"
	"github.com/shaunschembri/restreamer/pkg/restream/request"
)

func (r Restream) Start(ctx context.Context, playlistURL string) error {
	stream := &session{Restream: r}

	if err := stream.init(ctx, playlistURL); err != nil {
		return err
	}

	segmentsContext, cancel := context.WithCancel(ctx)

	done := make(chan struct{})
	go func() {
		defer close(done)

		stream.getSegments(segmentsContext)
		cancel()
	}()

	defer func() { cancel(); <-done }()

	return stream.run(ctx, segmentsContext, done)
}

func (r *session) run(ctx, segmentsContext context.Context, done <-chan struct{}) error {
	for {
		r.stateMu.Lock()
		bandwidth := r.currentBandwidth
		r.stateMu.Unlock()

		segments, sleepTime, err := r.SegmentProvider.Get(segmentsContext, bandwidth)
		if err != nil {
			select {
			case workerErr := <-r.errors:
				return workerErr
			default:
			}

			return streamError(ctx, err)
		}

		if err := r.enqueue(ctx, segments); err != nil {
			return streamError(ctx, err)
		}

		if r.complete() {
			return r.drain(ctx, done)
		}

		select {
		case <-ctx.Done():
			r.displayStats()

			return nil
		case err := <-r.errors:
			return err
		case <-time.After(sleepTime):
			r.displayStats()
		}
	}
}

func (r *session) complete() bool {
	complete, ok := r.SegmentProvider.(interface{ Complete() bool })

	return ok && complete.Complete()
}

func (r *session) drain(ctx context.Context, done <-chan struct{}) error {
	close(r.segments)

	select {
	case err := <-r.errors:
		return err
	case <-ctx.Done():
		return nil
	case <-done:
		select {
		case err := <-r.errors:
			return err
		default:
			return nil
		}
	}
}

func streamError(ctx context.Context, err error) error {
	if ctx.Err() == nil {
		return fmt.Errorf("stream failed: %w", err)
	}

	return nil
}

func (r *session) enqueue(ctx context.Context, segments []provider.Segment) error {
	for _, segment := range segments {
		select {
		case r.segments <- segment:
		case err := <-r.errors:
			return err
		case <-ctx.Done():
			return fmt.Errorf("enqueue segments: %w", ctx.Err())
		}
	}

	return nil
}

func (r *session) displayStats() {
	r.stateMu.Lock()
	defer r.stateMu.Unlock()

	statsString := fmt.Sprintf("Streamed: %5.1fMB | Calculated Bandwidth: %4.1fMb/s",
		float64(r.streamedBytes)/mbDivider, float64(r.currentBandwidth)/mbDivider)

	if r.decrypterInfo != "" {
		statsString += " | Decrypter " + r.decrypterInfo
	}

	log.Printf("%s | Playlist Type: %s", statsString, r.SegmentProvider.Info())
}

func (r *session) detectStream(ctx context.Context, playlistURL, userAgent string, maxBandwidth uint32) (provider.Provider, error) {
	request := request.New(userAgent)

	playlist, err := hls.GetPlaylist(ctx, request, playlistURL)
	if err != nil {
		return nil, fmt.Errorf("cannot get playlist: %w", err)
	}

	switch playlist.Type() {
	case m3u8.MEDIA:
		return hls.NewMedia(request).WithPlaylistURL(playlistURL), nil
	case m3u8.MASTER:
		return hls.NewMaster(request, maxBandwidth).WithPlaylist(playlist), nil
	default:
		return nil, fmt.Errorf("invalid playlist list type found at %s", playlistURL)
	}
}
