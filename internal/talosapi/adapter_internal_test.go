package talosapi

import (
	"testing"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"

	"github.com/deepworx/minos/internal/cluster"
)

// Replies as Talos v1.13 machined formats them for an AUTO dry run.
func TestParseApplyReply(t *testing.T) {
	tests := []struct {
		name    string
		mode    machineapi.ApplyConfigurationRequest_Mode
		details string
		want    cluster.ApplyResult
		wantErr bool
	}{
		{
			name:    "no changes",
			mode:    machineapi.ApplyConfigurationRequest_NO_REBOOT,
			details: "Dry run summary:\nApplied configuration without a reboot (skipped in dry-run).\nConfig diff:\n\nNo changes.",
			want:    cluster.ApplyResult{Mode: cluster.ModeNoReboot},
		},
		{
			name:    "reboot with diff",
			mode:    machineapi.ApplyConfigurationRequest_REBOOT,
			details: "Dry run summary:\nApplied configuration with a reboot (skipped in dry-run).\nConfig diff:\n\n--- a\n+++ b\n-x\n+y\n",
			want:    cluster.ApplyResult{Mode: cluster.ModeReboot, Changed: true, Diff: "--- a\n+++ b\n-x\n+y\n"},
		},
		{
			name:    "REBOOT is never assumed from an unresolved mode",
			mode:    machineapi.ApplyConfigurationRequest_AUTO,
			details: "Dry run summary:\nConfig diff:\n\nNo changes.",
			wantErr: true,
		},
		{
			name:    "summary without diff",
			mode:    machineapi.ApplyConfigurationRequest_NO_REBOOT,
			details: "Applied configuration without a reboot",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseApplyReply(tt.mode, tt.details)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
