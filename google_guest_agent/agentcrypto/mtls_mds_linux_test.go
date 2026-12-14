// Copyright 2023 Google LLC

// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at

//     https://www.apache.org/licenses/LICENSE-2.0

// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package agentcrypto

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/cfg"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/fakes"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/uefi"
	"github.com/GoogleCloudPlatform/guest-agent/metadata"
)

func TestReadAndWriteRootCACert(t *testing.T) {
	root := t.TempDir()
	v := uefi.VariableName{Name: "testname", GUID: "testguid", RootDir: root}
	j := &CredsJob{}

	fakeUefi := []byte("attr" + validCertPEM)
	path := filepath.Join(root, "testname-testguid")

	if err := os.WriteFile(path, fakeUefi, 0644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}
	defer os.Remove(path)

	crt := filepath.Join(root, "root.crt")

	ca, err := j.readRootCACert(v)
	if err != nil {
		t.Errorf("readRootCACert(%+v) failed unexpectedly with error: %v", v, err)
	}

	if err := j.writeRootCACert(context.Background(), ca.Content, crt); err != nil {
		t.Errorf("writeRootCACert(%s, %s) failed unexpectedly with error: %v", string(ca.Content), crt, err)
	}

	got, err := os.ReadFile(crt)
	if err != nil {
		t.Errorf("Failed to read expected root cert file: %v", err)
	}
	if string(got) != validCertPEM {
		t.Errorf("readAndWriteRootCACert(%+v, %s) = %s, want %s", v, crt, string(got), validCertPEM)
	}
}

func TestReadAndWriteRootCACertError(t *testing.T) {
	root := t.TempDir()
	v := uefi.VariableName{Name: "not", GUID: "exist", RootDir: root}
	j := &CredsJob{}

	// Non-existent UEFI variable.
	if _, err := j.readRootCACert(v); err == nil {
		t.Errorf("readRootCACert(%+v) succeeded unexpectedly for non-existent UEFI variable, want error", v)
	}

	// Invalid PEM certificate.
	fakeUefi := []byte("attr" + invalidCertPEM)
	path := filepath.Join(root, "testname-testguid")

	if err := os.WriteFile(path, fakeUefi, 0644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}
	defer os.Remove(path)

	if _, err := j.readRootCACert(v); err == nil {
		t.Errorf("readRootCACert(%+v) succeeded unexpectedly for invalid PEM certificate, want error", v)
	}
}

// setUmask sets the process umask for the duration of the test, so that the
// directory modes created by the code under test are deterministic.
func setUmask(t *testing.T, mask int) {
	t.Helper()
	old := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(old) })
}

func TestWriteRootCACertCreatesDir(t *testing.T) {
	setUmask(t, 0022)
	credsDir := filepath.Join(t.TempDir(), "google-mds-mtls")
	crt := filepath.Join(credsDir, rootCACertFileName)
	j := &CredsJob{}

	if err := j.writeRootCACert(t.Context(), []byte(validCertPEM), crt); err != nil {
		t.Fatalf("writeRootCACert(ctx, validCertPEM, %q) failed unexpectedly: %v", crt, err)
	}

	dirInfo, err := os.Stat(credsDir)
	if err != nil {
		t.Fatalf("os.Stat(%q) failed unexpectedly: %v", credsDir, err)
	}
	if got := dirInfo.Mode().Perm(); got != 0755 {
		t.Errorf("writeRootCACert(ctx, _, %q) created directory with mode %#o, want %#o", crt, got, 0755)
	}
}

func TestWriteClientCredentials(t *testing.T) {
	setUmask(t, 0022)
	credsDir := filepath.Join(t.TempDir(), "google-mds-mtls")
	clientKey := filepath.Join(credsDir, clientCredsFileName)
	j := &CredsJob{}
	want := "test-client-credentials"

	if err := j.writeClientCredentials([]byte(want), clientKey); err != nil {
		t.Fatalf("writeClientCredentials(%q, %q) failed unexpectedly: %v", want, clientKey, err)
	}

	dirInfo, err := os.Stat(credsDir)
	if err != nil {
		t.Fatalf("os.Stat(%q) failed unexpectedly: %v", credsDir, err)
	}
	if got := dirInfo.Mode().Perm(); got != 0755 {
		t.Errorf("writeClientCredentials(_, %q) created directory with mode %#o, want %#o", clientKey, got, 0755)
	}

	got, err := os.ReadFile(clientKey)
	if err != nil {
		t.Fatalf("os.ReadFile(%q) failed unexpectedly: %v", clientKey, err)
	}
	if string(got) != want {
		t.Errorf("writeClientCredentials(%q, %q) wrote %q, want %q", want, clientKey, got, want)
	}

	// The client credentials are meant to be readable by all processes on the
	// VM, like the plain HTTP metadata server endpoint.
	fileInfo, err := os.Stat(clientKey)
	if err != nil {
		t.Fatalf("os.Stat(%q) failed unexpectedly: %v", clientKey, err)
	}
	if got := fileInfo.Mode().Perm(); got != 0644 {
		t.Errorf("writeClientCredentials(_, %q) wrote file with mode %#o, want %#o", clientKey, got, 0644)
	}
}

func TestGetClientCredentials(t *testing.T) {
	ctx := context.WithValue(context.Background(), fakes.MDSOverride, "succeed")
	j := &CredsJob{
		client: fakes.NewFakeMDSClient(),
	}

	if _, err := j.getClientCredentials(ctx); err != nil {
		t.Errorf("getClientCredentials(ctx, client) failed unexpectedly with error: %v", err)
	}
}

func TestGetClientCredentialsError(t *testing.T) {
	ctx := context.Background()
	j := &CredsJob{
		client: fakes.NewFakeMDSClient(),
	}
	tests := []string{"fail_mds_connect", "fail_unmarshal"}

	for _, test := range tests {
		t.Run(test, func(t *testing.T) {
			ctx = context.WithValue(ctx, fakes.MDSOverride, test)
			if _, err := j.getClientCredentials(ctx); err == nil {
				t.Errorf("getClientCredentials(ctx, client) succeeded for %s, want error", test)
			}
		})
	}
}

func TestShouldEnable(t *testing.T) {
	ctx := context.Background()
	if err := cfg.Load(nil); err != nil {
		t.Fatalf("cfg.Load(nil) failed unexpectedly with error: %v", err)
	}

	defCfg := cfg.Get().MDS

	ctx = context.WithValue(ctx, fakes.MDSOverride, "succeed")
	j := &CredsJob{
		client: fakes.NewFakeMDSClient(),
	}

	tests := []struct {
		name   string
		mds    *metadata.Descriptor
		cfgVal *cfg.MDS
		want   bool
	}{
		{
			name:   "defaults",
			mds:    &metadata.Descriptor{},
			cfgVal: defCfg,
			want:   false,
		},
		{
			name:   "enable_from_cfg",
			mds:    &metadata.Descriptor{},
			cfgVal: &cfg.MDS{DisableHTTPSMdsSetup: false},
			want:   true,
		},
		{
			name: "enable_from_instance_attr",
			mds:  &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(false)}}},
			want: true,
		},
		{
			name: "disable_from_instance_attr",
			mds:  &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(true)}}},
			want: false,
		},
		{
			name: "enable_from_project_attr",
			mds:  &metadata.Descriptor{Project: metadata.Project{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(false)}}},
			want: true,
		},
		{
			name: "disable_from_project_attr",
			mds:  &metadata.Descriptor{Project: metadata.Project{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(true)}}},
			want: false,
		},
		{
			name: "enable_instance_disable_project_attr",
			mds:  &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(false)}}, Project: metadata.Project{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(true)}}},
			want: true,
		},
		{
			name: "enable_project_disable_instance_attr",
			mds:  &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(true)}}, Project: metadata.Project{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(false)}}},
			want: false,
		},
		{
			name:   "enable_both_attr_disable_cfg",
			mds:    &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(false)}}, Project: metadata.Project{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(false)}}},
			cfgVal: &cfg.MDS{DisableHTTPSMdsSetup: false},
			want:   true,
		},
		{
			name:   "disable_both_attr_enable_cfg",
			mds:    &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(true)}}, Project: metadata.Project{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(true)}}},
			cfgVal: &cfg.MDS{DisableHTTPSMdsSetup: true},
			want:   false,
		},
		{
			name:   "enable_proj_cfg_attr_disable_instance_attr",
			mds:    &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(true)}}, Project: metadata.Project{Attributes: metadata.Attributes{DisableHTTPSMdsSetup: mkbool(false)}}},
			cfgVal: &cfg.MDS{DisableHTTPSMdsSetup: false},
			want:   false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg.Get().MDS = test.cfgVal
			if got := j.shouldEnableJob(ctx, test.mds); got != test.want {
				t.Errorf("shouldEnableJob(ctx, %+v) = %t, want %t", test.mds, got, test.want)
			}
		})
	}
}

func TestShouldEnableError(t *testing.T) {
	ctx := context.WithValue(context.Background(), fakes.MDSOverride, "fail_mds_connect")
	j := &CredsJob{
		client: fakes.NewFakeMDSClient(),
	}

	if j.ShouldEnable(ctx) {
		t.Error("ShouldEnable(ctx) = true, want false")
	}
}

func TestCertificateDirFromUpdater(t *testing.T) {
	updater1Dir := t.TempDir()
	updater2Dir := t.TempDir()
	certUpdaters = map[string][]string{
		"updater1": {updater1Dir},
		"updater2": {"/does/not/exist", updater2Dir},
	}

	tests := []struct {
		updater string
		want    string
	}{
		{
			updater: "updater1",
			want:    updater1Dir,
		},
		{
			updater: "updater2",
			want:    updater2Dir,
		},
	}

	for _, test := range tests {
		t.Run(test.updater, func(t *testing.T) {
			got, err := certificateDirFromUpdater(test.updater)
			if err != nil {
				t.Errorf("certificateDirFromUpdater(%s) failed unexpectedly with error: %v", test.updater, err)
			}
			if got != test.want {
				t.Errorf("certificateDirFromUpdater(%s) = %s, want %s", test.updater, got, test.want)
			}
		})
	}
}

func TestCertificateDirFromUpdaterError(t *testing.T) {
	// Fail for unknown updater.
	_, err := certificateDirFromUpdater("unknown")
	if err == nil {
		t.Errorf("certificateDirFromUpdater(unknown) succeeded for unknown updater, want error")
	}

	// Fail for missing known cert dir.
	certUpdaters = map[string][]string{
		"updater1": {"/no/dir/exist"},
	}
	_, err = certificateDirFromUpdater("updater1")
	if err == nil {
		t.Errorf("certificateDirFromUpdater(unknown) succeeded for missing cert dir, want error")
	}
}

func mkbool(v bool) *bool {
	return &v
}

func TestSkipOSNativeStore(t *testing.T) {
	if err := cfg.Load(nil); err != nil {
		t.Fatalf("cfg.Load(nil) failed unexpectedly with error: %v", err)
	}

	j := &CredsJob{
		client: fakes.NewFakeMDSClient(),
	}

	tests := []struct {
		name   string
		mds    *metadata.Descriptor
		cfgVal *cfg.MDS
		want   bool
	}{
		{
			name: "defaults",
			mds:  &metadata.Descriptor{},
			want: false,
		},
		{
			name:   "enable_from_cfg",
			mds:    &metadata.Descriptor{},
			cfgVal: &cfg.MDS{HTTPSMDSEnableNativeStore: true},
			want:   true,
		},
		{
			name: "enable_from_instance_attr",
			mds:  &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(true)}}},
			want: true,
		},
		{
			name: "disable_from_instance_attr",
			mds:  &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(false)}}},
			want: false,
		},
		{
			name: "enable_from_project_attr",
			mds:  &metadata.Descriptor{Project: metadata.Project{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(true)}}},
			want: true,
		},
		{
			name: "disable_from_project_attr",
			mds:  &metadata.Descriptor{Project: metadata.Project{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(false)}}},
			want: false,
		},
		{
			name: "enable_instance_disable_project_attr",
			mds:  &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(true)}}, Project: metadata.Project{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(false)}}},
			want: true,
		},
		{
			name: "enable_project_disable_instance_attr",
			mds:  &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(false)}}, Project: metadata.Project{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(true)}}},
			want: false,
		},
		{
			name:   "enable_both_attr_disable_cfg",
			mds:    &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(true)}}, Project: metadata.Project{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(true)}}},
			cfgVal: &cfg.MDS{HTTPSMDSEnableNativeStore: false},
			want:   true,
		},
		{
			name:   "disable_both_attr_enable_cfg",
			mds:    &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(false)}}, Project: metadata.Project{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(false)}}},
			cfgVal: &cfg.MDS{HTTPSMDSEnableNativeStore: true},
			want:   false,
		},
		{
			name:   "enable_proj_cfg_attr_disable_instance_attr",
			mds:    &metadata.Descriptor{Instance: metadata.Instance{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(false)}}, Project: metadata.Project{Attributes: metadata.Attributes{HTTPSMDSEnableNativeStore: mkbool(true)}}},
			cfgVal: &cfg.MDS{HTTPSMDSEnableNativeStore: true},
			want:   false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg.Get().MDS = test.cfgVal
			if got := j.shouldUseNativeStore(test.mds); got != test.want {
				t.Errorf("shouldUseNativeStore(%+v) = %t, want %t", test.mds, got, test.want)
			}
		})
	}
}
