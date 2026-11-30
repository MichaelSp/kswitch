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

package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/MichaelSp/kswitch/pkg/config/migration"
	"github.com/MichaelSp/kswitch/pkg/config/validation"
	"github.com/MichaelSp/kswitch/types"
)

// LoadConfigFromFile takes a filename and de-serializes the contents into a Configuration object.
func LoadConfigFromFile(filepath string) (*types.Config, error) {
	// a config file is not required. Its ok if it does not exist.
	if _, err := os.Stat(filepath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	bytes, err := os.ReadFile(filepath)
	if err != nil {
		return nil, err
	}

	config := &types.Config{}
	if len(bytes) == 0 {
		return config, nil
	}

	err = yaml.Unmarshal(bytes, &config)
	if err != nil {
		return nil, fmt.Errorf("could not unmarshal config with path '%s': %w\nFix the reported YAML syntax or field types and retry. The file was left unchanged.", filepath, err)
	}
	// If version is missing and kubeconfig stores are absent, check for
	// legacy-only fields before attempting migration.
	if len(config.Version) == 0 && len(config.KubeconfigStores) == 0 {
		oldConfig := &types.ConfigOld{}
		if err := yaml.Unmarshal(bytes, &oldConfig); err != nil {
			return nil, fmt.Errorf("could not unmarshal config with path '%s': %w\nFix the reported YAML syntax or field types and retry. The file was left unchanged.", filepath, err)
		}
		if !hasLegacyConfigFields(bytes) {
			return nil, fmt.Errorf("switch config file %q is missing version and kubeconfigStores and does not contain legacy fields. Add version: v1alpha1 and kubeconfigStores, or restore the legacy kubeconfigPaths field. The file was left unchanged.", filepath)
		}
		return MigrateConfig(*oldConfig, filepath)
	}
	return config, nil
}

func hasLegacyConfigFields(data []byte) bool {
	var fields map[string]yaml.Node
	if err := yaml.Unmarshal(data, &fields); err != nil {
		return false
	}
	for _, name := range []string{"kubeconfigPaths", "kubeconfigRediscoveryInterval", "vaultAPIAddress"} {
		if _, ok := fields[name]; ok {
			return true
		}
	}
	return false
}

func MigrateConfig(old types.ConfigOld, filename string) (*types.Config, error) {
	for i, path := range old.KubeconfigPaths {
		if path.Store != types.StoreKindFilesystem && path.Store != types.StoreKindVault {
			return nil, fmt.Errorf("cannot migrate switch config file %q: kubeconfigPaths[%d].store %q is unsupported; use %q or %q. The file was left unchanged.", filename, i, path.Store, types.StoreKindFilesystem, types.StoreKindVault)
		}
	}

	new := migration.ConvertConfiguration(old)
	if errors := validation.ValidateConfig(&new); len(errors) > 0 {
		return nil, fmt.Errorf("cannot migrate invalid switch config file %q: %s\nFix the listed configuration fields and retry. The file was left unchanged.", filename, errors.ToAggregate().Error())
	}

	// First, copy the old configuration.
	file, err := os.Create(fmt.Sprintf("%s.old", filename))
	if err != nil {
		return nil, fmt.Errorf("failed to migrate SwitchConfig file: %w", err)
	}
	defer func() { _ = file.Close() }()

	output, err := yaml.Marshal(old)
	if err != nil {
		return nil, err
	}

	_, err = file.Write(output)
	if err != nil {
		return nil, err
	}

	// Then overwrite the configuration with the new format.
	fileNew, err := os.Create(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to migrate SwitchConfig file: %w", err)
	}
	defer func() { _ = fileNew.Close() }()

	output, err = yaml.Marshal(new)
	if err != nil {
		return nil, err
	}

	_, err = fileNew.Write(output)
	if err != nil {
		return nil, err
	}

	return &new, nil
}
