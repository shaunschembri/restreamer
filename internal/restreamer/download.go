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
	"github.com/spf13/viper"
)

var downloadCmd = &cobra.Command{
	Use:   "download",
	Short: "Download and save stream",
	RunE: func(cmd *cobra.Command, _ []string) error {
		streamID, _ := cmd.Flags().GetString("stream-id")
		fileName, _ := cmd.Flags().GetString("filename")
		if fileName == "" {
			if streamID == "." || streamID == ".." || strings.ContainsAny(streamID, `/\`) {
				return fmt.Errorf("invalid stream id %q for generated filename", streamID)
			}
			fileName = filepath.Join(viper.GetString("download.path"), fmt.Sprintf("%s_%d.ts", streamID, time.Now().Unix()))
		}

		file, err := os.Create(fileName)
		if err != nil {
			return fmt.Errorf("cannot open file %s: %w", fileName, err)
		}

		duration, _ := cmd.Flags().GetDuration("duration")
		segmentsContext, cancel := context.WithTimeout(context.Background(), duration)
		defer cancel()

		log.Printf("Starting to download stream with id %s for %v", streamID, duration)
		streamErr := start(segmentsContext, file, streamID)
		log.Printf("Download stream with id %s stopped", streamID)
		closeErr := file.Close()
		if closeErr != nil {
			closeErr = fmt.Errorf("cannot close file %s: %w", fileName, closeErr)
		}
		return errors.Join(streamErr, closeErr)
	},
}

func init() {
	downloadCmd.Flags().StringP("download-path", "d", ".", "path to store downloaded media")
	downloadCmd.Flags().StringP("filename", "f", "", "filename of downloaded media")
	downloadCmd.Flags().StringP("stream-id", "s", "", "stream id")
	downloadCmd.Flags().DurationP("duration", "t", time.Hour*12, "stream duration")

	bindFlagToConfig(downloadCmd, "download-path", "download.path")
	if err := downloadCmd.MarkFlagRequired("stream-id"); err != nil {
		log.Fatalln(err)
	}

	rootCmd.AddCommand(downloadCmd)
}
