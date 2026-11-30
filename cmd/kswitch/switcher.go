// Copyright 2021 The Kswitch authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package kswitch

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/bombsimon/logrusr/v4"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/MichaelSp/kswitch/pkg"

	"github.com/MichaelSp/kswitch/pkg/cache"
	merge_to_default "github.com/MichaelSp/kswitch/pkg/subcommands/merge-to-default"
	"github.com/MichaelSp/kswitch/pkg/util"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"

	switchconfig "github.com/MichaelSp/kswitch/pkg/config"
	"github.com/MichaelSp/kswitch/pkg/config/validation"
	"github.com/MichaelSp/kswitch/pkg/store"
	storetypes "github.com/MichaelSp/kswitch/pkg/store/types"
	"github.com/MichaelSp/kswitch/types"
)

const (
	vaultTokenFileName          = ".vault-token"
	defaultKubeconfigName       = "config"
	defaultKubeconfigPath       = "$HOME/.kube/config"
	linuxEnvKubeconfigSeperator = ":"
)

var (
	// root command
	kubeconfigPath    string
	kubeconfigName    string
	showPreview       bool
	deleteContext     bool
	unsetContext      bool
	currentContext    bool
	writeToKubeconfig bool

	// vault store
	storageBackend          string
	vaultAPIAddressFromFlag string

	// hook command
	configPath     string
	stateDirectory string
	hookName       string
	runImmediately bool

	// version command
	version   string
	buildDate string

	showDebugLogs bool
	noIndex       bool

	rootCommand = &cobra.Command{
		Use:     "kswitch",
		Short:   "Launch the switch binary",
		Long:    `The kubectx for operators.`,
		Version: version,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// Commands that make sense without the shell wrapper (bootstrap/introspection)
			exempt := map[string]bool{"init": true, "version": true, "merge-to-default-kubeconfig": true, "__complete": true, "__completeNoDesc": true}
			if !exempt[cmd.Name()] && os.Getenv("KSWITCH_SHELL_WRAPPER") != "1" {
				fmt.Fprintln(os.Stderr, "kswitch must be invoked via the kswitch shell function, not directly.")
				fmt.Fprintln(os.Stderr, "")
				fmt.Fprintln(os.Stderr, "To set up the shell function, add this to your shell rc file:")
				fmt.Fprintln(os.Stderr, "  bash/zsh:   source <(kswitch init bash)")
				fmt.Fprintln(os.Stderr, "  fish:       kswitch init fish | source")
				fmt.Fprintln(os.Stderr, "  powershell: kswitch init powershell >> $PROFILE")
				fmt.Fprintln(os.Stderr, "")
				fmt.Fprintln(os.Stderr, "Then open a new shell or re-source your rc file and run: kswitch")
				os.Exit(1)
			}
			return nil
		},
		Args: func(cmd *cobra.Command, args []string) error {
			switch {
			case deleteContext:
				if err := cobra.ExactArgs(1)(cmd, args); err != nil {
					return err
				}
			case unsetContext || currentContext:
				if err := cobra.NoArgs(cmd, args); err != nil {
					return err
				}
			}
			return cmd.ParseFlags(args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case deleteContext:
				return deleteContextCmd.RunE(cmd, args)
			case unsetContext:
				return unsetContextCmd.RunE(cmd, args)
			case currentContext:
				return currentContextCmd.RunE(cmd, args)
			}

			if len(args) > 0 {
				switch args[0] {
				case "-":
					return previousContextCmd.RunE(cmd, args[1:])
				case ".":
					return lastContextCmd.RunE(cmd, args[1:])
				default:
					return setContextCmd.RunE(cmd, args)
				}
			}

			stores, config, err := initialize()
			if err != nil {
				return err
			}

			// config file setting overwrites the command line default (--showPreview true)
			if showPreview && config.ShowPreview != nil && !*config.ShowPreview {
				showPreview = false
			}

			// config file can enable write-to-kubeconfig by default; CLI flag overrides
			if !writeToKubeconfig && config.WriteToKubeconfig != nil && *config.WriteToKubeconfig {
				writeToKubeconfig = true
			}

			kubeconfigPath, contextName, err := pkg.Switcher(stores, config, stateDirectory, noIndex, showPreview)
			if err != nil {
				return err
			}
			if writeToKubeconfig && kubeconfigPath != nil && contextName != nil {
				kubeconfigData, readErr := os.ReadFile(*kubeconfigPath)
				if readErr != nil {
					return fmt.Errorf("failed to read temporary kubeconfig: %w", readErr)
				}
				result, mergeErr := merge_to_default.MergeDataToTarget(kubeconfigData, merge_to_default.ResolveWriteTarget())
				if mergeErr != nil {
					return mergeErr
				}
				reportNewContext(&result.Destination, contextName)
				return nil
			}
			reportNewContext(kubeconfigPath, contextName)
			return nil
		},
		SilenceUsage: true,
	}
)

func init() {
	setFlagsForContextCommands(rootCommand)
	rootCommand.Flags().BoolVarP(&deleteContext, "d", "d", false, "delete desired context. Context name is required")
	rootCommand.Flags().BoolVarP(&unsetContext, "unset", "u", false, "unset current context")
	rootCommand.Flags().BoolVarP(&currentContext, "current", "c", false, "show current context")
	rootCommand.Flags().BoolVarP(&writeToKubeconfig, "write", "w", false, "merge selected context into the real KUBECONFIG (or ~/.kube/config) and set current-context")
}

func NewCommandStartKswitch() *cobra.Command {
	return rootCommand
}

func setCommonFlags(command *cobra.Command) {
	command.Flags().BoolVar(
		&showDebugLogs,
		"debug",
		false,
		"show debug logs")
	command.Flags().BoolVar(
		&noIndex,
		"no-index",
		false,
		"stores do not read from index files. The index is refreshed.")
	command.Flags().StringVar(
		&kubeconfigPath,
		"kubeconfig-path",
		defaultKubeconfigPath,
		"path to be recursively searched for kubeconfigs. Can be a file or a directory on the local filesystem or a path in Vault.")
	command.Flags().StringVar(
		&stateDirectory,
		"state-directory",
		os.ExpandEnv("$HOME/.kube/switch-state"),
		"path to the local directory used for storing internal state.")
}

func initialize() ([]storetypes.KubeconfigStore, *types.Config, error) {
	if showDebugLogs {
		logrus.SetLevel(logrus.DebugLevel)
	}

	configFilePath := util.ExpandEnv(configPath)
	config, err := switchconfig.LoadConfigFromFile(configFilePath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read switch config file: %w", err)
	}

	if config != nil {
		if errList := validation.ValidateConfig(config); len(errList) > 0 {
			return nil, nil, fmt.Errorf("switch configuration file %q contains errors: %s\nFix the listed fields and retry. The file was left unchanged.", configFilePath, errList.ToAggregate().Error())
		}
	} else {
		config = &types.Config{}
	}

	if kubeconfigName == defaultKubeconfigName {
		if config.KubeconfigName != nil && *config.KubeconfigName != "" {
			kubeconfigName = *config.KubeconfigName
		}
	}

	storeFromFlags := getStoreFromFlagAndEnv(config)
	if storeFromFlags != nil {
		config.KubeconfigStores = append(config.KubeconfigStores, *storeFromFlags)
	}

	if len(config.KubeconfigStores) == 0 {
		return nil, nil, fmt.Errorf("you need to point kswitch to a kubeconfig file. This can be done by setting the environment variable KUBECONFIG, setting the flag --kubeconfig-path, having a default kubeconfig file at ~/.kube/config or providing a switch configuration file")
	}

	var (
		stores                          []storetypes.KubeconfigStore
		digitalOceanStoreAddedViaConfig bool
	)
	for _, kubeconfigStoreFromConfig := range config.KubeconfigStores {
		if kubeconfigStoreFromConfig.KubeconfigName != nil && *kubeconfigStoreFromConfig.KubeconfigName != "" {
			kubeconfigName = *kubeconfigStoreFromConfig.KubeconfigName
		}

		// All stores are built through the registry (see pkg/store/registry.go),
		// so adding a new store kind requires no change here.
		s, err := store.Create(kubeconfigStoreFromConfig, store.Dependencies{
			KubeconfigName:          kubeconfigName,
			StateDirectory:          stateDirectory,
			VaultAPIAddressFromFlag: vaultAPIAddressFromFlag,
			VaultTokenFileName:      vaultTokenFileName,
		})
		if err != nil {
			// optional stores (required: false) must not abort the whole startup
			if kubeconfigStoreFromConfig.Required != nil && !*kubeconfigStoreFromConfig.Required {
				logrus.Debugf("skipping optional store %q: %v", kubeconfigStoreFromConfig.Kind, err)
				continue
			}
			return nil, nil, err
		}

		// remember that the Digital Ocean store was explicitly configured so we
		// don't additionally add it with the default configuration below
		if kubeconfigStoreFromConfig.Kind == types.StoreKindDigitalOcean {
			digitalOceanStoreAddedViaConfig = true
		}

		// the factory opted out for this environment (e.g. Digital Ocean without a doctl config)
		if s == nil {
			continue
		}

		if showDebugLogs {
			s.GetLogger().Logger.SetLevel(logrus.DebugLevel)
		}

		// Add cache to the store
		// defaults to in-memory cache -> prevents duplicate reads of the same kubeconfig
		if cacheCfg := kubeconfigStoreFromConfig.Cache; cacheCfg == nil {
			s, err = cache.New("memory", s, nil)
		} else {
			s, err = cache.New(cacheCfg.Kind, s, cacheCfg)
		}
		if err != nil {
			return nil, nil, err
		}
		stores = append(stores, s)
	}

	// the Digital Ocean store is enabled by default for a seamless experience for `doctl` users (automatically discovers the `doctl` config file with stored credentials)
	// this is optional, so don't care about errors
	if !digitalOceanStoreAddedViaConfig {
		doStore, _ := store.NewDigitalOceanStore(types.KubeconfigStore{
			ID:   new("doDefaultStore"),
			Kind: types.StoreKindDigitalOcean,
			// for users with outdated `doctl` configs, don't show errors if they have no explicitly enabled the DO backing store
			Required:   new(false),
			ShowPrefix: new(true),
		})
		if doStore != nil {
			// we found a valid `doctl` config, hence add Digital Ocean as a backing store with default configuration
			s, err := cache.New("memory", doStore, nil)
			if err != nil {
				return nil, nil, err
			}
			stores = append(stores, s)
		}
	}

	// auto-enable the kind store when the `kind` binary is available in PATH and
	// not already explicitly configured — kind takes precedence over filesystem
	// entries for the same cluster via deduplicateKindContexts.
	kindConfigured := false
	for _, sc := range config.KubeconfigStores {
		if sc.Kind == types.StoreKindKind {
			kindConfigured = true
			break
		}
	}
	if !kindConfigured {
		if _, err := exec.LookPath("kind"); err == nil {
			kindStore, err := store.NewKindStore(types.KubeconfigStore{
				ID:         new("kindDefaultStore"),
				Kind:       types.StoreKindKind,
				Required:   new(false),
				ShowPrefix: new(true),
			})
			if kindStore != nil && err == nil {
				s, err := cache.New("memory", kindStore, nil)
				if err != nil {
					return nil, nil, err
				}
				stores = append(stores, s)
			}
		}
	}

	// set 'logr' log implementation for the controller-runtime (otherwise controller-runtime code cannot log)
	log := logrusr.New(logrus.New())
	logf.SetLogger(log)

	// Wire up peer-store references for kubernetes stores that target a specific
	// cluster via storeID (format: store://<store-id>/<context-path>).
	if err := store.ResolvePeerStoresForAll(stores); err != nil {
		return nil, nil, fmt.Errorf("failed to resolve peer stores: %w", err)
	}

	return stores, config, nil
}

// getStoreFromFlagAndEnv translates the kubeconfig flag --kubeconfig-path & environment variable KUBECONFIG into a
// dedicated store in addition to the stores configured in the switch-config.yaml.
// This way, it is "just another store" -> does not need special handling
func getStoreFromFlagAndEnv(config *types.Config) *types.KubeconfigStore {
	var paths []string

	pathFromFlag := getKubeconfigPathFromFlag()
	if len(pathFromFlag) > 0 {
		logrus.Debugf("Using kubeconfig path from flag %s", pathFromFlag)
		paths = append(paths, pathFromFlag)
	}

	kubeconfigPathFromEnv := os.Getenv("KUBECONFIG")

	pathsFromEnv := strings.SplitSeq(kubeconfigPathFromEnv, linuxEnvKubeconfigSeperator)

	for path := range pathsFromEnv {
		if !isDuplicatePath(config.KubeconfigStores, path) && !strings.HasSuffix(path, ".tmp") && path != "" {
			// the KUBECONFIG env sets a unique, non kswitch set, env variable to a kubeconfig.
			paths = append(paths, util.ExpandEnv(path))
			logrus.Debugf("Adding kubeconfig path from KUBECONFIG env %s", kubeconfigPathFromEnv)
		}
	}

	if len(paths) == 0 {
		return nil
	}

	return &types.KubeconfigStore{
		ID:             new("env-and-flag"),
		Kind:           types.StoreKind(storageBackend),
		KubeconfigName: new(kubeconfigName),
		Paths:          paths,
		ShowPrefix:     new(false),
	}
}

// getKubeconfigPathFromFlag gets the kubeconfig path configured in the flag --kubeconfig-path
// does not add the path in case the configured path does not exist
// this is to not require a kubeconfig file in the default location
func getKubeconfigPathFromFlag() string {
	if len(kubeconfigPath) == 0 {
		return ""
	}

	kubeconfigPath = strings.ReplaceAll(kubeconfigPath, "~", "$HOME")
	if kubeconfigPath == defaultKubeconfigPath {
		// do not return, if the kubeconfig under the default kubeconfig path does not exist
		if _, err := os.Stat(os.ExpandEnv(defaultKubeconfigPath)); err != nil {
			return ""
		}
		// the kubeconfig under the default path exists -> return it.
		return os.ExpandEnv(defaultKubeconfigPath)
	}

	// the flag sets a non-default kubeconfig path
	return os.ExpandEnv(kubeconfigPath)
}

// isDuplicatePath searches through all kubeconfig stores in the switch-config.yaml and checks if the
// given path is already configured in any of these stores
// returns true if it is already configureed
func isDuplicatePath(kubeconfigStores []types.KubeconfigStore, newPath string) bool {
	// O(n square) operation
	// but fortunately it is highly unlikely that there are many stores and paths configured
	for _, store := range kubeconfigStores {
		if slices.Contains(store.Paths, newPath) {
			return true
		}
	}
	return false
}
