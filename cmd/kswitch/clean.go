// Copyright 2021 The Kswitch authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package kswitch

import (
	"errors"
	"fmt"

	"github.com/MichaelSp/kswitch/pkg"
	"github.com/MichaelSp/kswitch/pkg/index"
	"github.com/MichaelSp/kswitch/pkg/subcommands/clean"
	"github.com/spf13/cobra"
)

var (
	cleanCmd = &cobra.Command{
		Use:     "clean",
		Aliases: []string{"refresh"},
		Short:   "Cleans temporary kubeconfigs and caches, and refreshes search indexes",
		Long:    `Cleans the temporary kubeconfig files in $HOME/.kube/switch_tmp, flushes every cache, and rebuilds search indexes using live discovery as with --no-index. Does not switch context.`,
		Args:    cobra.NoArgs,
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			stores, config, err := initialize()
			if err != nil {
				return err
			}
			if err := clean.Clean(stores); err != nil {
				return err
			}
			for _, store := range stores {
				searchIndex, err := index.New(store.GetLogger(), store.GetKind(), stateDirectory, store.GetID())
				if err != nil {
					return err
				}
				if err := searchIndex.Delete(); err != nil {
					return err
				}
			}
			contexts, err := pkg.DoSearch(stores, config, stateDirectory, true)
			if err != nil {
				return err
			}
			var searchErrors []error
			for context := range *contexts {
				if context.Error != nil {
					searchErrors = append(searchErrors, context.Error)
				}
			}
			if err := errors.Join(searchErrors...); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "Refreshed search indexes.")
			return err
		},
	}
)

func init() {
	rootCommand.AddCommand(cleanCmd)
	setFlagsForContextCommands(cleanCmd)
}
