package restreamer

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

type app struct {
	config *viper.Viper
}

func Main() error {
	cmd, err := newRootCommand()
	if err != nil {
		return err
	}

	if err := cmd.Execute(); err != nil {
		return fmt.Errorf("execute command: %w", err)
	}

	return nil
}

func newRootCommand() (*cobra.Command, error) {
	application := &app{config: viper.New()}

	var configFile string

	root := &cobra.Command{
		Use:           "restreamer",
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(_ *cobra.Command, _ []string) error {
			return application.readConfig(configFile)
		},
	}

	root.PersistentFlags().StringVarP(&configFile, "config", "c", "", "config file")
	root.PersistentFlags().Float64P("max-bandwidth", "m", 10, "max bandwidth in mb/sec")
	root.PersistentFlags().Float64P("read-buffer", "b", 1, "read buffer in MB")

	for _, name := range []string{"max-bandwidth", "read-buffer"} {
		if err := application.config.BindPFlag(name, root.PersistentFlags().Lookup(name)); err != nil {
			return nil, fmt.Errorf("bind %s: %w", name, err)
		}
	}

	download, err := application.newDownloadCommand()
	if err != nil {
		return nil, err
	}

	server, err := application.newServerCommand()
	if err != nil {
		return nil, err
	}

	root.AddCommand(download, server)

	return root, nil
}

func (a *app) readConfig(configFile string) error {
	if configFile != "" {
		a.config.SetConfigFile(configFile)
	} else {
		a.config.SetConfigName("restreamer")
		a.config.SetConfigType("yaml")

		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("find home directory: %w", err)
		}

		a.config.AddConfigPath(filepath.Join(home, ".restreamer"))
	}

	if err := a.config.ReadInConfig(); err != nil {
		return fmt.Errorf("read configuration: %w", err)
	}

	return nil
}
