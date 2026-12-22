// Package talosapi is the production adapter of the cluster port. It talks
// to the nodes' Talos API and, through it, to the cluster's Kubernetes API.
// All credentials are derived in memory from the decrypted secrets bundle;
// nothing is written to disk.
package talosapi

import (
	"time"

	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/role"

	"github.com/deepworx/minos/internal/state"
)

// clockSkew back-dates client certs so that a node whose clock is slightly
// behind still accepts them.
const clockSkew = time.Minute

// ClientConfig builds a talosconfig for the cluster with a fresh os:admin
// client cert signed by the bundle's OS CA and valid for ttl. Endpoints are
// the control planes; nodes are all declared nodes.
func ClientConfig(c *state.Cluster, b *secrets.Bundle, ttl time.Duration) (*clientconfig.Config, error) {
	signer := *b
	signer.Clock = secrets.NewFixedClock(time.Now().Add(-clockSkew))
	crt, err := signer.GenerateTalosAPIClientCertificateWithTTL(role.MakeSet(role.Admin), ttl+clockSkew)
	if err != nil {
		return nil, err
	}

	var endpoints, nodes []string
	for _, n := range c.ControlPlanes() {
		endpoints = append(endpoints, n.Address)
	}
	for _, n := range c.Nodes {
		nodes = append(nodes, n.Address)
	}
	name := c.Data.ClusterName
	cfg := clientconfig.NewConfig(name, endpoints, b.Certs.OS.Crt, crt)
	cfg.Contexts[name].Nodes = nodes

	return cfg, nil
}
