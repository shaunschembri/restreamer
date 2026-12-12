package hls

import (
	"context"
	"fmt"
	"time"

	"github.com/grafov/m3u8"

	"github.com/shaunschembri/restreamer/pkg/restream/provider"
	"github.com/shaunschembri/restreamer/pkg/restream/request"
)

const mbDivider = 1048576

type Media struct {
	request      request.Request
	playlistURL  string
	lastMediaSeq uint64
	hasMediaSeq  bool
	complete     bool
}

func NewMedia(request request.Request) *Media {
	return &Media{
		request: request,
	}
}

func (m Media) WithPlaylistURL(playlistURL string) *Media {
	m.playlistURL = playlistURL

	return &m
}

func (m Media) Info() string {
	return "Media"
}

func (m *Media) Get(ctx context.Context, _ uint32) ([]provider.Segment, time.Duration, error) {
	playlist, err := GetPlaylist(ctx, m.request, m.playlistURL)
	if err != nil {
		return nil, 0, err
	}

	mediaPlaylist, ok := playlist.playlist.(*m3u8.MediaPlaylist)
	if !ok {
		return nil, 0, fmt.Errorf("cannot assert to a media playlist from url %s", m.playlistURL)
	}

	m.complete = mediaPlaylist.Closed

	newSegmentsFound := false
	mediaSeq := mediaPlaylist.SeqNo
	segments := make([]provider.Segment, 0)

	var (
		key     *m3u8.Key
		lastSeq uint64
	)

	for _, mediaSegment := range mediaPlaylist.Segments {
		if mediaSegment == nil {
			continue
		}

		seq := mediaSeq
		mediaSeq++

		if mediaSegment.Key != nil {
			key = mediaSegment.Key
		}

		if !m.isNew(seq) {
			continue
		}

		segment, err := m.segment(mediaSegment, key, playlist, seq)
		if err != nil {
			return nil, 0, err
		}

		segments = append(segments, segment)
		lastSeq = seq
		newSegmentsFound = true
	}

	if newSegmentsFound {
		m.lastMediaSeq, m.hasMediaSeq = lastSeq, true
	}

	// Reload playlist according to https://tools.ietf.org/html/draft-pantos-http-live-streaming-19#section-6.3.4
	reloadPlaylistAfter := time.Duration(mediaPlaylist.TargetDuration * float64(time.Second))

	if !newSegmentsFound {
		reloadPlaylistAfter /= 2
	}

	return segments, reloadPlaylistAfter, nil
}

func (m *Media) Complete() bool {
	return m.complete
}

func (m *Media) isNew(seq uint64) bool {
	return !m.hasMediaSeq || seq > m.lastMediaSeq
}

func (m *Media) segment(mediaSegment *m3u8.MediaSegment, key *m3u8.Key, playlist *Playlist, seq uint64) (provider.Segment, error) {
	url, err := m.request.ResolveReference(mediaSegment.URI, playlist.referenceURL)
	if err != nil {
		return provider.Segment{}, fmt.Errorf("cannot resolve reference URL: %w", err)
	}

	segment := provider.Segment{URL: url.String(), KeyMethod: "NONE", Duration: mediaSegment.Duration}

	segment.KeyChanged = mediaSegment.Key != nil

	if key == nil {
		return segment, nil
	}

	segment.KeyMethod = key.Method

	if key.URI != "" {
		keyURL, err := m.request.ResolveReference(key.URI, playlist.referenceURL)
		if err != nil {
			return provider.Segment{}, fmt.Errorf("cannot resolve key URL: %w", err)
		}

		segment.KeyURL = keyURL.String()
	}

	segment.IV = key.IV

	if segment.KeyMethod == "AES-128" && segment.IV == "" {
		segment.IV = fmt.Sprintf("%032x", seq)
	}

	return segment, nil
}
