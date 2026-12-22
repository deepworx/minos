// Portions of this file are derived from talhelper v3.1.17
// (https://github.com/budimanjojo/talhelper): pkg/talos/input.go,
// pkg/talos/schematic.go, pkg/config/defaults.go and pkg/talos/validate.go.
//
// Copyright (c) 2022, Budiman Jojo. All rights reserved.
// Licensed under the BSD 3-Clause License; see third_party/talhelper/LICENSE.

package render

import (
	"fmt"
	"strings"

	coreconfig "github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/generate"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/state"
)

const imageFactory = "factory.talos.dev"

// newInput builds machinery's generate input with the options and field
// overrides talhelper uses, so the base config matches talhelper's.
func newInput(c *state.Cluster, b *secrets.Bundle, contract *coreconfig.VersionContract) (*generate.Input, error) {
	d := c.Data
	input, err := generate.NewInput(
		d.ClusterName,
		"https://"+d.ClusterEndpoint+":6443",
		strings.TrimPrefix(d.KubernetesVersion, "v"),
		generate.WithVersionContract(contract),
		generate.WithSecretsBundle(b),
		generate.WithDNSDomain(d.ClusterDomain),
	)
	if err != nil {
		return nil, err
	}
	input.PodNet = d.PodSubnets
	input.ServiceNet = d.ServiceSubnets
	input.AdditionalMachineCertSANs = nil
	input.AdditionalSubjectAltNames = []string{d.ClusterEndpoint}

	return input, nil
}

// TargetInstaller is the installer the cluster's nodes should run: the
// declared Talos version and the ID of the declared schematic, hashed
// offline.
func TargetInstaller(c *state.Cluster) (cluster.Installer, error) {
	id, err := c.Schematic.ID()
	if err != nil {
		return cluster.Installer{}, fmt.Errorf("schematic ID: %w", err)
	}

	return cluster.Installer{Version: c.Data.TalosVersion, SchematicID: id}, nil
}

// Installer is the cluster's TargetInstaller together with the Image
// Factory installer image that installs it, derived from one source so the
// two cannot disagree.
func Installer(c *state.Cluster) (cluster.Installer, string, error) {
	target, err := TargetInstaller(c)
	if err != nil {
		return cluster.Installer{}, "", err
	}
	repo := "metal-installer"
	if c.Installer.SecureBoot {
		repo += "-secureboot"
	}

	return target, fmt.Sprintf("%s/%s/%s:%s", imageFactory, repo, target.SchematicID, target.Version), nil
}

// InstallerImage is the Image Factory installer image of the cluster's
// TargetInstaller.
func InstallerImage(c *state.Cluster) (string, error) {
	_, image, err := Installer(c)

	return image, err
}

// metalMode is the validation.RuntimeMode of bare-metal installs.
type metalMode struct{}

func (metalMode) String() string        { return "metal" }
func (metalMode) RequiresInstall() bool { return true }
func (metalMode) InContainer() bool     { return false }
