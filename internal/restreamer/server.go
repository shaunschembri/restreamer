package restreamer

import (
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/spf13/cobra"
)

func (a *app) newServerCommand() (*cobra.Command, error) {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Start HTTP server",
		RunE: func(_ *cobra.Command, _ []string) error {
			addr := fmt.Sprintf("%s:%d", a.config.GetString("server.address"), a.config.GetInt("server.port"))

			mux := http.NewServeMux()
			mux.HandleFunc("/", a.httpStream)

			server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}

			log.Printf("Starting HTTP server on %s", addr)

			if err := server.ListenAndServe(); err != nil {
				return fmt.Errorf("serve HTTP: %w", err)
			}

			return nil
		},
	}
	cmd.Flags().IntP("http-port", "p", 1230, "http server listening port")
	cmd.Flags().StringP("http-address", "a", "127.0.0.1", "http server bind address")

	if err := a.config.BindPFlag("server.port", cmd.Flags().Lookup("http-port")); err != nil {
		return nil, fmt.Errorf("bind HTTP port: %w", err)
	}

	if err := a.config.BindPFlag("server.address", cmd.Flags().Lookup("http-address")); err != nil {
		return nil, fmt.Errorf("bind HTTP address: %w", err)
	}

	return cmd, nil
}

type responseWriter struct {
	http.ResponseWriter

	started bool
}

func (w *responseWriter) Write(payload []byte) (int, error) {
	w.started = true

	n, err := w.ResponseWriter.Write(payload)
	if err != nil {
		return n, fmt.Errorf("write response: %w", err)
	}

	return n, nil
}

func (a *app) httpStream(writer http.ResponseWriter, request *http.Request) {
	streamID := request.URL.Path[1:]

	streamURL, ok := a.streamURL(streamID)
	if !ok {
		http.NotFound(writer, request)

		return
	}

	log.Printf("Starting to restream stream with id %q", streamID)

	response := &responseWriter{ResponseWriter: writer}
	if err := a.start(request.Context(), response, streamURL); err != nil {
		log.Printf("Restream failed: %v", err)

		if !response.started && request.Context().Err() == nil {
			http.Error(writer, "Unable to start stream", http.StatusBadGateway)
		}

		return
	}

	log.Printf("Restream of stream with id %q stopped", streamID)
}
