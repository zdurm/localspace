package config

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"

	"go.yaml.in/yaml/v3"

	"github.com/sanlilab/localspace/internal/contract"
)

type Connections struct {
	Services   map[string]contract.ConnectionSpec            `yaml:"services"`
	Workspaces map[string]map[string]contract.ConnectionMode `yaml:"workspaces,omitempty"`
}

var connectionName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func ValidateConnectionMode(mode contract.ConnectionMode) error {
	switch mode {
	case "", contract.ConnectionAuto, contract.ConnectionLocal, contract.ConnectionRemote:
		return nil
	}
	return contract.Errorf(contract.Invalid, "connection mode %q must be auto, local or remote", mode)
}

func (c Connections) Validate() error {
	for name, s := range c.Services {
		if !connectionName.MatchString(name) {
			return contract.Errorf(contract.Invalid, "invalid connection name %q", name)
		}
		if err := ValidateConnectionMode(s.Mode); err != nil {
			return err
		}
		if scheme := s.Local.Scheme; scheme != "" && scheme != "http" && scheme != "https" && scheme != "ws" && scheme != "wss" {
			return contract.Errorf(contract.Invalid, "connection %s has an invalid local scheme", name)
		}
		if s.Local.Workspace == "" || s.Local.Service == "" {
			return contract.Errorf(contract.Invalid, "connection %s needs local workspace and service", name)
		}
		if s.Remote.URL != "" {
			u, err := url.Parse(s.Remote.URL)
			if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ws" && u.Scheme != "wss") {
				return contract.Errorf(contract.Invalid, "connection %s remote URL must use http, https, ws or wss without embedded credentials", name)
			}

			if u.Port() != "" {
				port, e := strconv.Atoi(u.Port())
				if e != nil || port < 1 || port > 65535 {
					return contract.Errorf(contract.Invalid, "connection %s has an invalid remote port", name)
				}
			}
		}
		if s.Mode == contract.ConnectionRemote && s.Remote.URL == "" {
			return contract.Errorf(contract.Invalid, "connection %s has no remote profile", name)
		}
	}
	for workspace, modes := range c.Workspaces {
		if workspace == "" {
			return contract.Errorf(contract.Invalid, "connection workspace cannot be empty")
		}
		for name, mode := range modes {
			s, ok := c.Services[name]
			if !ok {
				return contract.Errorf(contract.Invalid, "unknown connection %s", name)
			}
			if err := ValidateConnectionMode(mode); err != nil {
				return err
			}
			if mode == contract.ConnectionRemote && s.Remote.URL == "" {
				return contract.Errorf(contract.Invalid, "connection %s has no remote profile", name)
			}
		}
	}
	return nil
}

// ChangeConnectionMode holds the config lock across read/modify/write, preserving concurrent edits.
func ChangeConnectionMode(change contract.ConnectionModeChange) (Connections, error) {
	var result Connections
	err := updateSection("connections", func(node *yaml.Node) (any, error) {
		var c Connections
		if node.Kind != 0 {
			if err := node.Decode(&c); err != nil {
				return nil, fmt.Errorf("decode connections: %w", err)
			}
		}
		s, ok := c.Services[change.Name]
		if !ok {
			return nil, contract.Errorf(contract.NotFound, "unknown connection %s", change.Name)
		}
		if change.Workspace == "" {
			s.Mode = change.Mode
			c.Services[change.Name] = s
		} else {
			if c.Workspaces == nil {
				c.Workspaces = map[string]map[string]contract.ConnectionMode{}
			}
			if c.Workspaces[change.Workspace] == nil {
				c.Workspaces[change.Workspace] = map[string]contract.ConnectionMode{}
			}
			if change.Mode == "" {
				delete(c.Workspaces[change.Workspace], change.Name)
			} else {
				c.Workspaces[change.Workspace][change.Name] = change.Mode
			}
		}
		if err := c.Validate(); err != nil {
			return nil, err
		}
		result = c
		return c, nil
	})
	return result, err
}
