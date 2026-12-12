package restreamer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func (a *app) newDownloadCommand() (*cobra.Command, error) {
	cmd := &cobra.Command{
		Use:   "download",
		Short: "Download and save stream",
		RunE:  a.download,
	}

	cmd.Flags().StringP("download-path", "d", ".", "path to store downloaded media")
	cmd.Flags().StringP("filename", "f", "", "filename of downloaded media")
	cmd.Flags().StringP("stream-id", "s", "", "stream id")
	cmd.Flags().DurationP("duration", "t", time.Hour*12, "stream duration")

	if err := a.config.BindPFlag("download.path", cmd.Flags().Lookup("download-path")); err != nil {
		return nil, fmt.Errorf("bind download path: %w", err)
	}

	if err := cmd.MarkFlagRequired("stream-id"); err != nil {
		return nil, fmt.Errorf("mark stream id required: %w", err)
	}

	return cmd, nil
}

func (a *app) download(cmd *cobra.Command, _ []string) error {
	streamID, _ := cmd.Flags().GetString("stream-id")

	streamURL, ok := a.streamURL(streamID)
	if !ok {
		return fmt.Errorf("url for stream with id %s not found in config", streamID)
	}

	fileName, _ := cmd.Flags().GetString("filename")

	if fileName == "" {
		if streamID == "." || streamID == ".." || strings.ContainsAny(streamID, `/\`) {
			return fmt.Errorf("invalid stream id %q for generated filename", streamID)
		}

		fileName = filepath.Join(a.config.GetString("download.path"), fmt.Sprintf("%s_%d.ts", streamID, time.Now().Unix()))
	}

	file, err := os.Create(fileName)
	if err != nil {
		return fmt.Errorf("cannot open file %s: %w", fileName, err)
	}

	duration, _ := cmd.Flags().GetDuration("duration")

	ctx, cancel := context.WithTimeout(cmd.Context(), duration)
	defer cancel()

	log.Printf("Starting to download stream with id %s for %v", streamID, duration)

	streamErr := a.start(ctx, file, streamURL)

	log.Printf("Download stream with id %s stopped", streamID)

	closeErr := file.Close()
	if closeErr != nil {
		closeErr = fmt.Errorf("cannot close file %s: %w", fileName, closeErr)
	}

	return errors.Join(streamErr, closeErr)
}
