// Copyright 2019 Google LLC

// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at

//     https://www.apache.org/licenses/LICENSE-2.0

// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/cfg"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/events/sshtrustedca"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/osinfo"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/run"
	"github.com/GoogleCloudPlatform/guest-agent/metadata"
	"github.com/GoogleCloudPlatform/guest-agent/utils"
	"github.com/google/go-cmp/cmp"
)

func TestFilterGoogleLines(t *testing.T) {
	cmpslice := func(a, b []string) bool {
		if len(a) != len(b) {
			return false
		}
		for idx := 0; idx < len(a); idx++ {
			if a[idx] != b[idx] {
				return false
			}
		}
		return true
	}

	var tests = []struct {
		contents, want []string
	}{
		{
			[]string{
				"line1",
				"line2",
				googleComment,
				"line3 after google comment",
				"line4",
				googleBlockStart,
				"line5 inside google block",
				"line6 inside google block",
				googleBlockEnd,
				"line7",
			},
			[]string{
				"line1",
				"line2",
				"line4",
				"line7",
			},
		},
		{
			[]string{
				"line1",
				"line2",
				googleBlockEnd,
				"line3",
				"line4",
			},
			[]string{
				"line1",
				"line2",
				"line3",
				"line4",
			},
		},
		{
			[]string{
				googleBlockStart,
				"line1 inside google block",
				"line2 inside google block",
				googleBlockEnd,
				"line3",
			},
			[]string{
				"line3",
			},
		},
		{
			[]string{
				googleBlockStart,
				"line1 inside google block",
				googleBlockStart,
				"line2 inside google block",
				googleBlockEnd,
				"line3",
				googleBlockEnd,
				"line4",
			},
			[]string{
				"line3",
				"line4",
			},
		},
		{
			[]string{
				googleBlockEnd,
				googleBlockStart,
				"line1 inside google block",
				"line2 inside google block",
				googleComment,
				googleBlockEnd,
				"line3",
			},
			[]string{
				"line3",
			},
		},
	}

	for idx, tt := range tests {
		// The additional "\n" at the end is because Unix text files are expected to end in a newline
		if res := filterGoogleLines(strings.Join(tt.contents, "\n") + "\n"); !cmpslice(res, tt.want) {
			t.Errorf("test %v\nwant:\n%v\ngot:\n%v\n", idx, tt.want, res)
		}
	}
}

func TestUpdateNSSwitchConfig(t *testing.T) {
	oslogin := " cache_oslogin oslogin"

	var tests = []struct {
		contents, want []string
		enable         bool
	}{
		{
			contents: []string{
				"line1",
				"passwd: line2",
				"group: line3",
			},
			want: []string{
				"line1",
				"passwd: line2" + oslogin,
				"group: line3" + oslogin,
			},
			enable: true,
		},
		{
			contents: []string{
				"line1",
				"passwd: line2" + oslogin,
				"group: line3" + oslogin,
			},
			want: []string{
				"line1",
				"passwd: line2",
				"group: line3",
			},
			enable: false,
		},
		{
			contents: []string{
				"line1",
				"passwd: line2" + oslogin,
				"group: line3" + oslogin,
			},
			want: []string{
				"line1",
				"passwd: line2" + oslogin,
				"group: line3" + oslogin,
			},
			enable: true,
		},
		{
			contents: []string{
				"line1",
				"passwd: line2" + oslogin + " some_other_service",
				"group: line3" + oslogin + " another_service",
			},
			want: []string{
				"line1",
				"passwd: line2 some_other_service",
				"group: line3 another_service",
			},
			enable: false,
		},
	}

	for idx, tt := range tests {
		contents := strings.Join(tt.contents, "\n") + "\n"
		want := strings.Join(tt.want, "\n") + "\n"

		if res := updateNSSwitchConfig(contents, tt.enable); res != want {
			t.Errorf("test %v\nwant:\n%v\ngot:\n%v\n", idx, want, res)
		}
	}
}
func TestUpdateSSHConfig(t *testing.T) {
	challengeResponseEnable := "ChallengeResponseAuthentication yes"
	authorizedKeysCommand := "AuthorizedKeysCommand /usr/bin/google_authorized_keys"
	authorizedKeysCommandSk := "AuthorizedKeysCommand /usr/bin/google_authorized_keys_sk"
	authorizedKeysUser := "AuthorizedKeysCommandUser root"
	authorizedPrincipalsCommand := "AuthorizedPrincipalsCommand /usr/bin/google_authorized_principals %u %k"
	authorizedPrincipalsUser := "AuthorizedPrincipalsCommandUser root"
	trustedUserCAKeys := "TrustedUserCAKeys " + sshtrustedca.DefaultPipePath
	twoFactorAuthMethods := "AuthenticationMethods publickey,keyboard-interactive"
	includePerUserConfigs := matchBlockIndent + sourcePerUserConfigs
	matchblock1 := `Match User sa_*`
	matchblock2 := `       AuthenticationMethods publickey`

	var tests = []struct {
		contents, want                             []string
		enable, twofactor, skey, reqCerts, cfgCert bool
	}{
		{
			// Full block is created, any others removed.
			contents: []string{
				"line1",
				googleBlockStart,
				"line2",
				googleBlockEnd,
			},
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				twoFactorAuthMethods,
				challengeResponseEnable,
				googleBlockEnd,
				"line1",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				matchblock1,
				matchblock2,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: true,
			skey:      false,
			reqCerts:  false,
			cfgCert:   true,
		},
		{
			// Full block is created, any others removed.
			contents: []string{
				"line1",
				googleBlockStart,
				"line2",
				googleBlockEnd,
			},
			want: []string{
				googleBlockStart,
				authorizedKeysCommand,
				authorizedKeysUser,
				twoFactorAuthMethods,
				challengeResponseEnable,
				googleBlockEnd,
				"line1",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				matchblock1,
				matchblock2,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: true,
			skey:      false,
			reqCerts:  false,
			cfgCert:   false,
		},
		{
			// Full block is created, google comments removed.
			contents: []string{
				"line1",
				googleComment,
				"line2",
				"line3",
			},
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				twoFactorAuthMethods,
				challengeResponseEnable,
				googleBlockEnd,
				"line1",
				"line3",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				matchblock1,
				matchblock2,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: true,
			skey:      false,
			reqCerts:  false,
			cfgCert:   true,
		},
		{
			// Full block is created, google comments removed.
			contents: []string{
				"line1",
				googleComment,
				"line2",
				"line3",
			},
			want: []string{
				googleBlockStart,
				authorizedKeysCommand,
				authorizedKeysUser,
				twoFactorAuthMethods,
				challengeResponseEnable,
				googleBlockEnd,
				"line1",
				"line3",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				matchblock1,
				matchblock2,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: true,
			skey:      false,
			reqCerts:  false,
			cfgCert:   false,
		},
		{
			// Block is created without two-factor options.
			contents: []string{
				"line1",
				"line2",
			},
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: false,
			skey:      false,
			reqCerts:  false,
			cfgCert:   true,
		},
		{
			// Block is created without two-factor options.
			contents: []string{
				"line1",
				"line2",
			},
			want: []string{
				googleBlockStart,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: false,
			skey:      false,
			reqCerts:  false,
			cfgCert:   false,
		},
		{
			// Existing block is removed.
			contents: []string{
				"line1",
				"line2",
				googleBlockStart,
				"line3",
				googleBlockEnd,
			},
			want: []string{
				"line1",
				"line2",
			},
			enable:    false,
			twofactor: true,
			skey:      false,
			reqCerts:  true,
			cfgCert:   true,
		},
		{
			// Existing block is removed.
			contents: []string{
				"line1",
				"line2",
				googleBlockStart,
				"line3",
				googleBlockEnd,
			},
			want: []string{
				"line1",
				"line2",
			},
			enable:    false,
			twofactor: true,
			skey:      false,
			reqCerts:  false,
			cfgCert:   false,
		},
		{
			// Skey binary is chosen instead.
			contents: []string{
				"line1",
				"line2",
				googleBlockStart,
				"line3",
				googleBlockEnd,
			},
			want: []string{
				googleBlockStart,
				authorizedKeysCommandSk,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: false,
			skey:      true,
			reqCerts:  false,
			cfgCert:   false,
		},
		{
			// Skey enablement disables certificates.
			contents: []string{
				"line1",
				"line2",
				googleBlockStart,
				"line3",
				googleBlockEnd,
			},
			want: []string{
				googleBlockStart,
				authorizedKeysCommandSk,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: false,
			skey:      true,
			reqCerts:  true,
			cfgCert:   true,
		},
		{
			// Skey binary is chosen instead.
			contents: []string{
				"line1",
				"line2",
				googleBlockStart,
				"line3",
				googleBlockEnd,
			},
			want: []string{
				googleBlockStart,
				authorizedKeysCommandSk,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: false,
			skey:      true,
			reqCerts:  false,
			cfgCert:   false,
		},
		{
			// Keys are disabled by metadata.
			contents: []string{
				"line1",
				"line2",
				googleBlockStart,
				"line3",
				googleBlockEnd,
			},
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: false,
			skey:      false,
			reqCerts:  true,
			cfgCert:   true,
		},
		{
			// Metadata overrides config.
			contents: []string{
				"line1",
				"line2",
				googleBlockStart,
				"line3",
				googleBlockEnd,
			},
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				includePerUserConfigs,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: false,
			skey:      false,
			reqCerts:  true,
			cfgCert:   false,
		},
	}

	if err := cfg.Load(nil); err != nil {
		t.Fatalf("Failed to initialize configuration manager: %+v", err)
	}

	config := cfg.Get()
	defaultCertAuthConfig := config.OSLogin.CertAuthentication

	for idx, tt := range tests {
		contents := strings.Join(tt.contents, "\n") + "\n"
		want := strings.Join(tt.want, "\n") + "\n"
		config.OSLogin.CertAuthentication = tt.cfgCert

		if res := updateSSHConfig(contents, tt.enable, tt.twofactor, tt.skey, tt.reqCerts, osinfo.OSInfo{OS: "debian", Version: osinfo.Ver{Major: 12}}); res != want {
			t.Errorf("test %v\nwant:\n%v\ngot:\n%v\n", idx, want, res)
		}
	}

	config.OSLogin.CertAuthentication = defaultCertAuthConfig
}

func TestSupportsSSHDInclude(t *testing.T) {
	tests := []struct {
		name string
		info osinfo.OSInfo
		want bool
	}{
		{
			name: "ubuntu-16",
			info: osinfo.OSInfo{OS: "ubuntu", VersionID: "16.04", Version: osinfo.Ver{Major: 16, Minor: 4, Length: 2}},
			want: false,
		},
		{
			name: "ubuntu-18",
			info: osinfo.OSInfo{OS: "ubuntu", VersionID: "18.04", Version: osinfo.Ver{Major: 18, Minor: 4, Length: 2}},
			want: false,
		},
		{
			name: "ubuntu-14",
			info: osinfo.OSInfo{OS: "ubuntu", VersionID: "14.04", Version: osinfo.Ver{Major: 14, Minor: 4, Length: 2}},
			want: false,
		},
		{
			name: "ubuntu-19",
			info: osinfo.OSInfo{OS: "ubuntu", VersionID: "19.10", Version: osinfo.Ver{Major: 19, Minor: 10, Length: 2}},
			want: false,
		},
		{
			name: "ubuntu-unknown-version",
			info: osinfo.OSInfo{OS: "ubuntu"},
			want: true,
		},
		{
			name: "ubuntu-20",
			info: osinfo.OSInfo{OS: "ubuntu", VersionID: "20.04", Version: osinfo.Ver{Major: 20, Minor: 4, Length: 2}},
			want: true,
		},
		{
			name: "ubuntu-22",
			info: osinfo.OSInfo{OS: "ubuntu", VersionID: "22.04", Version: osinfo.Ver{Major: 22, Minor: 4, Length: 2}},
			want: true,
		},
		{
			name: "rhel-6",
			info: osinfo.OSInfo{OS: "rhel", VersionID: "6.10", Version: osinfo.Ver{Major: 6, Minor: 10, Length: 2}},
			want: false,
		},
		{
			name: "rhel-7",
			info: osinfo.OSInfo{OS: "rhel", VersionID: "7.9", Version: osinfo.Ver{Major: 7, Minor: 9, Length: 2}},
			want: false,
		},
		{
			name: "rhel-8-minorless",
			info: osinfo.OSInfo{OS: "rhel", VersionID: "8", Version: osinfo.Ver{Major: 8, Length: 1}},
			want: true,
		},
		{
			name: "rhel-8.0",
			info: osinfo.OSInfo{OS: "rhel", VersionID: "8.0", Version: osinfo.Ver{Major: 8, Minor: 0, Length: 2}},
			want: false,
		},
		{
			name: "rhel-8.1",
			info: osinfo.OSInfo{OS: "rhel", VersionID: "8.1", Version: osinfo.Ver{Major: 8, Minor: 1, Length: 2}},
			want: false,
		},
		{
			name: "rhel-8.2",
			info: osinfo.OSInfo{OS: "rhel", VersionID: "8.2", Version: osinfo.Ver{Major: 8, Minor: 2, Length: 2}},
			want: false,
		},
		{
			name: "rhel-8.5",
			info: osinfo.OSInfo{OS: "rhel", VersionID: "8.5", Version: osinfo.Ver{Major: 8, Minor: 5, Length: 2}},
			want: false,
		},
		{
			name: "rhel-8.6",
			info: osinfo.OSInfo{OS: "rhel", VersionID: "8.6", Version: osinfo.Ver{Major: 8, Minor: 6, Length: 2}},
			want: true,
		},
		{
			name: "rhel-9",
			info: osinfo.OSInfo{OS: "rhel", VersionID: "9.4", Version: osinfo.Ver{Major: 9, Minor: 4, Length: 2}},
			want: true,
		},
		{
			name: "rhel-unknown-version",
			info: osinfo.OSInfo{OS: "rhel"},
			want: true,
		},
		{
			name: "centos-7",
			info: osinfo.OSInfo{OS: "centos", VersionID: "7", Version: osinfo.Ver{Major: 7, Length: 1}},
			want: false,
		},
		{
			name: "centos-8-minorless",
			info: osinfo.OSInfo{OS: "centos", VersionID: "8", Version: osinfo.Ver{Major: 8, Length: 1}},
			want: true,
		},
		{
			name: "centos-8.5",
			info: osinfo.OSInfo{OS: "centos", VersionID: "8.5", Version: osinfo.Ver{Major: 8, Minor: 5, Length: 2}},
			want: false,
		},
		{
			name: "centos-linux-8",
			info: osinfo.OSInfo{OS: "centos", PrettyName: "CentOS Linux 8", VersionID: "8", Version: osinfo.Ver{Major: 8, Length: 1}},
			want: false,
		},
		{
			name: "centos-linux-8-core",
			info: osinfo.OSInfo{OS: "centos", PrettyName: "CentOS Linux 8 (Core)", VersionID: "8", Version: osinfo.Ver{Major: 8, Length: 1}},
			want: false,
		},
		{
			name: "centos-stream-8",
			info: osinfo.OSInfo{OS: "centos", PrettyName: "CentOS Stream 8", VersionID: "8", Version: osinfo.Ver{Major: 8, Length: 1}},
			want: true,
		},
		{
			name: "ol-7",
			info: osinfo.OSInfo{OS: "ol", VersionID: "7.9", Version: osinfo.Ver{Major: 7, Minor: 9, Length: 2}},
			want: false,
		},
		{
			name: "ol-8.5",
			info: osinfo.OSInfo{OS: "ol", VersionID: "8.5", Version: osinfo.Ver{Major: 8, Minor: 5, Length: 2}},
			want: false,
		},
		{
			name: "ol-8.6",
			info: osinfo.OSInfo{OS: "ol", VersionID: "8.6", Version: osinfo.Ver{Major: 8, Minor: 6, Length: 2}},
			want: true,
		},
		{
			name: "scientific-7",
			info: osinfo.OSInfo{OS: "scientific", VersionID: "7.9", Version: osinfo.Ver{Major: 7, Minor: 9, Length: 2}},
			want: false,
		},
		{
			name: "rocky-8.4",
			info: osinfo.OSInfo{OS: "rocky", VersionID: "8.4", Version: osinfo.Ver{Major: 8, Minor: 4, Length: 2}},
			want: false,
		},
		{
			name: "rocky-8.6",
			info: osinfo.OSInfo{OS: "rocky", VersionID: "8.6", Version: osinfo.Ver{Major: 8, Minor: 6, Length: 2}},
			want: true,
		},
		{
			name: "almalinux-8.3",
			info: osinfo.OSInfo{OS: "almalinux", VersionID: "8.3", Version: osinfo.Ver{Major: 8, Minor: 3, Length: 2}},
			want: false,
		},
		{
			name: "almalinux-8.6",
			info: osinfo.OSInfo{OS: "almalinux", VersionID: "8.6", Version: osinfo.Ver{Major: 8, Minor: 6, Length: 2}},
			want: true,
		},
		{
			name: "sles-11",
			info: osinfo.OSInfo{OS: "sles", VersionID: "11.4", Version: osinfo.Ver{Major: 11, Minor: 4, Length: 2}},
			want: false,
		},
		{
			name: "sles-12",
			info: osinfo.OSInfo{OS: "sles", VersionID: "12.5", Version: osinfo.Ver{Major: 12, Minor: 5, Length: 2}},
			want: false,
		},
		{
			name: "sles-sap-12",
			info: osinfo.OSInfo{OS: "sles_sap", VersionID: "12.5", Version: osinfo.Ver{Major: 12, Minor: 5, Length: 2}},
			want: false,
		},
		{
			name: "sles-unknown-version",
			info: osinfo.OSInfo{OS: "sles"},
			want: true,
		},
		{
			name: "sles-15-ga",
			info: osinfo.OSInfo{OS: "sles", VersionID: "15", Version: osinfo.Ver{Major: 15, Length: 1}},
			want: false,
		},
		{
			name: "sles-15.2",
			info: osinfo.OSInfo{OS: "sles", VersionID: "15.2", Version: osinfo.Ver{Major: 15, Minor: 2, Length: 2}},
			want: false,
		},
		{
			name: "sles-15.3",
			info: osinfo.OSInfo{OS: "sles", VersionID: "15.3", Version: osinfo.Ver{Major: 15, Minor: 3, Length: 2}},
			want: true,
		},
		{
			name: "sles-sap-15-ga",
			info: osinfo.OSInfo{OS: "sles_sap", VersionID: "15", Version: osinfo.Ver{Major: 15, Length: 1}},
			want: false,
		},
		{
			name: "sles-sap-15.2",
			info: osinfo.OSInfo{OS: "sles_sap", VersionID: "15.2", Version: osinfo.Ver{Major: 15, Minor: 2, Length: 2}},
			want: false,
		},
		{
			name: "sles-sap-15.3",
			info: osinfo.OSInfo{OS: "sles_sap", VersionID: "15.3", Version: osinfo.Ver{Major: 15, Minor: 3, Length: 2}},
			want: true,
		},
		{
			name: "opensuse-13.2",
			info: osinfo.OSInfo{OS: "opensuse", VersionID: "13.2", Version: osinfo.Ver{Major: 13, Minor: 2, Length: 2}},
			want: false,
		},
		{
			name: "opensuse-leap-42.3",
			info: osinfo.OSInfo{OS: "opensuse", VersionID: "42.3", Version: osinfo.Ver{Major: 42, Minor: 3, Length: 2}},
			want: false,
		},
		{
			name: "opensuse-unknown-version",
			info: osinfo.OSInfo{OS: "opensuse"},
			want: true,
		},
		{
			name: "opensuse-leap-15.2",
			info: osinfo.OSInfo{OS: "opensuse-leap", VersionID: "15.2", Version: osinfo.Ver{Major: 15, Minor: 2, Length: 2}},
			want: false,
		},
		{
			name: "opensuse-leap-15.3",
			info: osinfo.OSInfo{OS: "opensuse-leap", VersionID: "15.3", Version: osinfo.Ver{Major: 15, Minor: 3, Length: 2}},
			want: true,
		},
		{
			name: "opensuse-leap-16",
			info: osinfo.OSInfo{OS: "opensuse-leap", VersionID: "16.0", Version: osinfo.Ver{Major: 16, Minor: 0, Length: 2}},
			want: true,
		},
		{
			name: "opensuse-leap-unknown-version",
			info: osinfo.OSInfo{OS: "opensuse-leap"},
			want: true,
		},
		{
			name: "sles-16",
			info: osinfo.OSInfo{OS: "sles", VersionID: "16.0", Version: osinfo.Ver{Major: 16, Minor: 0, Length: 2}},
			want: true,
		},
		{
			name: "sle-micro-5",
			info: osinfo.OSInfo{OS: "sle-micro", VersionID: "5.5", Version: osinfo.Ver{Major: 5, Minor: 5, Length: 2}},
			want: true,
		},
		{
			name: "debian-9",
			info: osinfo.OSInfo{OS: "debian", VersionID: "9", Version: osinfo.Ver{Major: 9, Length: 1}},
			want: false,
		},
		{
			name: "debian-10",
			info: osinfo.OSInfo{OS: "debian", VersionID: "10", Version: osinfo.Ver{Major: 10, Length: 1}},
			want: false,
		},
		{
			name: "debian-11",
			info: osinfo.OSInfo{OS: "debian", VersionID: "11", Version: osinfo.Ver{Major: 11, Length: 1}},
			want: true,
		},
		{
			name: "debian-unknown-version",
			info: osinfo.OSInfo{OS: "debian"},
			want: true,
		},
		{
			name: "debian-12",
			info: osinfo.OSInfo{OS: "debian", VersionID: "12", Version: osinfo.Ver{Major: 12, Length: 1}},
			want: true,
		},
		{
			name: "empty-osinfo",
			info: osinfo.OSInfo{},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := supportsSSHDInclude(tc.info); got != tc.want {
				t.Errorf("supportsSSHDInclude(%+v) = %t, want %t", tc.info, got, tc.want)
			}
		})
	}
}

func TestOSVersionString(t *testing.T) {
	tests := []struct {
		name string
		info osinfo.OSInfo
		want string
	}{
		{
			name: "prefers-version-id-with-zero-padding",
			info: osinfo.OSInfo{OS: "ubuntu", VersionID: "18.04", Version: osinfo.Ver{Major: 18, Minor: 4, Length: 2}},
			want: "18.04",
		},
		{
			name: "falls-back-to-version-string",
			info: osinfo.OSInfo{OS: "ubuntu", Version: osinfo.Ver{Major: 18, Minor: 4, Length: 2}},
			want: "18.4",
		},
		{
			name: "falls-back-to-major-only-version-string",
			info: osinfo.OSInfo{OS: "debian", Version: osinfo.Ver{Major: 10, Length: 1}},
			want: "10",
		},
		{
			name: "empty-osinfo",
			info: osinfo.OSInfo{},
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := osVersionString(tc.info); got != tc.want {
				t.Errorf("osVersionString(%+v) = %q, want %q", tc.info, got, tc.want)
			}
		})
	}
}

func TestUpdateSSHConfigInclude(t *testing.T) {
	if err := cfg.Load(nil); err != nil {
		t.Fatalf("cfg.Load(nil) failed: %v", err)
	}
	defaultCertAuthConfig := cfg.Get().OSLogin.CertAuthentication
	t.Cleanup(func() {
		cfg.Get().OSLogin.CertAuthentication = defaultCertAuthConfig
	})
	cfg.Get().OSLogin.CertAuthentication = true

	authorizedKeysCommand := "AuthorizedKeysCommand /usr/bin/google_authorized_keys"
	authorizedKeysUser := "AuthorizedKeysCommandUser root"
	authorizedPrincipalsCommand := "AuthorizedPrincipalsCommand /usr/bin/google_authorized_principals %u %k"
	authorizedPrincipalsUser := "AuthorizedPrincipalsCommandUser root"
	trustedUserCAKeys := "TrustedUserCAKeys " + sshtrustedca.DefaultPipePath
	twoFactorAuthMethods := "AuthenticationMethods publickey,keyboard-interactive"
	challengeResponseEnable := "ChallengeResponseAuthentication yes"
	matchblock1 := `Match User sa_*`
	matchblock2 := `       AuthenticationMethods publickey`

	defaultContents := []string{"line1", "line2"}

	tests := []struct {
		name      string
		info      osinfo.OSInfo
		twofactor bool
		contents  []string
		want      []string
	}{
		{
			name:     "debian-10-no-2fa",
			info:     osinfo.OSInfo{OS: "debian", VersionID: "10", Version: osinfo.Ver{Major: 10, Length: 1}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name:     "debian-11-no-2fa",
			info:     osinfo.OSInfo{OS: "debian", VersionID: "11", Version: osinfo.Ver{Major: 11, Length: 1}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				matchBlockIndent + sourcePerUserConfigs,
				googleBlockEnd,
			},
		},
		{
			name:     "ubuntu-16.04-no-2fa",
			info:     osinfo.OSInfo{OS: "ubuntu", VersionID: "16.04", Version: osinfo.Ver{Major: 16, Minor: 4, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name:     "ubuntu-18.04-no-2fa",
			info:     osinfo.OSInfo{OS: "ubuntu", VersionID: "18.04", Version: osinfo.Ver{Major: 18, Minor: 4, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name: "ubuntu-18.04-strips-stale-include",
			info: osinfo.OSInfo{OS: "ubuntu", VersionID: "18.04", Version: osinfo.Ver{Major: 18, Minor: 4, Length: 2}},
			contents: []string{
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				sourcePerUserConfigs,
				googleBlockEnd,
			},
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name:      "ubuntu-18.04-with-2fa",
			info:      osinfo.OSInfo{OS: "ubuntu", VersionID: "18.04", Version: osinfo.Ver{Major: 18, Minor: 4, Length: 2}},
			twofactor: true,
			contents:  defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				twoFactorAuthMethods,
				challengeResponseEnable,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchblock1,
				matchblock2,
				googleBlockEnd,
			},
		},
		{
			name:     "ubuntu-20.04-no-2fa",
			info:     osinfo.OSInfo{OS: "ubuntu", VersionID: "20.04", Version: osinfo.Ver{Major: 20, Minor: 4, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				matchBlockIndent + sourcePerUserConfigs,
				googleBlockEnd,
			},
		},
		{
			name:     "rhel-7-no-2fa",
			info:     osinfo.OSInfo{OS: "rhel", VersionID: "7.9", Version: osinfo.Ver{Major: 7, Minor: 9, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name:     "rhel-8.5-no-2fa",
			info:     osinfo.OSInfo{OS: "rhel", VersionID: "8.5", Version: osinfo.Ver{Major: 8, Minor: 5, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name:     "rhel-8.6-no-2fa",
			info:     osinfo.OSInfo{OS: "rhel", VersionID: "8.6", Version: osinfo.Ver{Major: 8, Minor: 6, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				matchBlockIndent + sourcePerUserConfigs,
				googleBlockEnd,
			},
		},
		{
			name:     "centos-linux-8-no-2fa",
			info:     osinfo.OSInfo{OS: "centos", PrettyName: "CentOS Linux 8", VersionID: "8", Version: osinfo.Ver{Major: 8, Length: 1}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name:     "centos-stream-8-no-2fa",
			info:     osinfo.OSInfo{OS: "centos", PrettyName: "CentOS Stream 8", VersionID: "8", Version: osinfo.Ver{Major: 8, Length: 1}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				matchBlockIndent + sourcePerUserConfigs,
				googleBlockEnd,
			},
		},
		{
			name:     "sles-12-no-2fa",
			info:     osinfo.OSInfo{OS: "sles", VersionID: "12.5", Version: osinfo.Ver{Major: 12, Minor: 5, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name:      "sles-sap-12-with-2fa",
			info:      osinfo.OSInfo{OS: "sles_sap", VersionID: "12.5", Version: osinfo.Ver{Major: 12, Minor: 5, Length: 2}},
			twofactor: true,
			contents:  defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				twoFactorAuthMethods,
				challengeResponseEnable,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchblock1,
				matchblock2,
				googleBlockEnd,
			},
		},
		{
			name:     "sles-15.2-no-2fa",
			info:     osinfo.OSInfo{OS: "sles", VersionID: "15.2", Version: osinfo.Ver{Major: 15, Minor: 2, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name:     "opensuse-leap-42.3-no-2fa",
			info:     osinfo.OSInfo{OS: "opensuse", VersionID: "42.3", Version: osinfo.Ver{Major: 42, Minor: 3, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name:     "opensuse-leap-15.2-no-2fa",
			info:     osinfo.OSInfo{OS: "opensuse-leap", VersionID: "15.2", Version: osinfo.Ver{Major: 15, Minor: 2, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
			},
		},
		{
			name:     "sles-15.5-no-2fa",
			info:     osinfo.OSInfo{OS: "sles", VersionID: "15.5", Version: osinfo.Ver{Major: 15, Minor: 5, Length: 2}},
			contents: defaultContents,
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				matchAllDirective,
				matchBlockIndent + sourcePerUserConfigs,
				googleBlockEnd,
			},
		},
		{
			name: "debian-12-trailing-match-block-upgrades-stale-footer",
			info: osinfo.OSInfo{OS: "debian", VersionID: "12", Version: osinfo.Ver{Major: 12, Length: 1}},
			contents: []string{
				"Port 22",
				"Match Address 203.0.113.0/24",
				"    PermitRootLogin no",
				googleBlockStart,
				sourcePerUserConfigs,
				googleBlockEnd,
			},
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				googleBlockEnd,
				"Port 22",
				"Match Address 203.0.113.0/24",
				"    PermitRootLogin no",
				googleBlockStart,
				matchAllDirective,
				matchBlockIndent + sourcePerUserConfigs,
				googleBlockEnd,
			},
		},
		{
			name:      "debian-12-trailing-match-block-with-2fa",
			info:      osinfo.OSInfo{OS: "debian", VersionID: "12", Version: osinfo.Ver{Major: 12, Length: 1}},
			twofactor: true,
			contents: []string{
				"Port 22",
				"Match Address 203.0.113.0/24",
				"    PermitRootLogin no",
			},
			want: []string{
				googleBlockStart,
				trustedUserCAKeys,
				authorizedPrincipalsCommand,
				authorizedPrincipalsUser,
				authorizedKeysCommand,
				authorizedKeysUser,
				twoFactorAuthMethods,
				challengeResponseEnable,
				googleBlockEnd,
				"Port 22",
				"Match Address 203.0.113.0/24",
				"    PermitRootLogin no",
				googleBlockStart,
				matchAllDirective,
				matchBlockIndent + sourcePerUserConfigs,
				matchblock1,
				matchblock2,
				googleBlockEnd,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			contents := strings.Join(tc.contents, "\n") + "\n"
			want := strings.Join(tc.want, "\n") + "\n"
			got := updateSSHConfig(contents, true, tc.twofactor, false, false, tc.info)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("updateSSHConfig(%q, true, %t, false, false, %+v) diff (-want +got):\n%s", contents, tc.twofactor, tc.info, diff)
			}
		})
	}
}

type noopRunner struct{}

func (noopRunner) Quiet(context.Context, string, ...string) error { return nil }
func (noopRunner) WithOutput(context.Context, string, ...string) *run.Result {
	return &run.Result{}
}
func (noopRunner) WithOutputTimeout(context.Context, time.Duration, string, ...string) *run.Result {
	return &run.Result{}
}
func (noopRunner) WithCombinedOutput(context.Context, string, ...string) *run.Result {
	return &run.Result{}
}

func TestWriteSSHConfigAndDirsUnsupportedInclude(t *testing.T) {
	if err := cfg.Load(nil); err != nil {
		t.Fatalf("cfg.Load(nil) failed: %v", err)
	}
	defaultCertAuthConfig := cfg.Get().OSLogin.CertAuthentication
	oldRunClient := run.Client
	t.Cleanup(func() {
		cfg.Get().OSLogin.CertAuthentication = defaultCertAuthConfig
		run.Client = oldRunClient
	})
	cfg.Get().OSLogin.CertAuthentication = true
	run.Client = noopRunner{}

	temp := t.TempDir()
	sshdPath := filepath.Join(temp, "sshd_config")
	dirs := []string{
		filepath.Join(temp, "google-sudoers.d"),
		filepath.Join(temp, "google-users.d"),
	}
	if err := os.WriteFile(sshdPath, []byte("Port 22\n"), 0644); err != nil {
		t.Fatalf("os.WriteFile(%q) failed: %v", sshdPath, err)
	}

	ubuntu1804 := osinfo.OSInfo{OS: "ubuntu", VersionID: "18.04", Version: osinfo.Ver{Major: 18, Minor: 4, Length: 2}}

	// Enable OS Login without 2FA: Include is omitted, existing config preserved.
	if err := writeSSHConfig(sshdPath, true, false, false, false, ubuntu1804); err != nil {
		t.Fatalf("writeSSHConfig(%q, enable) = %v, want nil", sshdPath, err)
	}
	gotEnabled, err := os.ReadFile(sshdPath)
	if err != nil {
		t.Fatalf("os.ReadFile(%q) failed: %v", sshdPath, err)
	}
	wantEnabled := strings.Join([]string{
		googleBlockStart,
		"TrustedUserCAKeys " + sshtrustedca.DefaultPipePath,
		"AuthorizedPrincipalsCommand /usr/bin/google_authorized_principals %u %k",
		"AuthorizedPrincipalsCommandUser root",
		"AuthorizedKeysCommand /usr/bin/google_authorized_keys",
		"AuthorizedKeysCommandUser root",
		googleBlockEnd,
		"Port 22",
	}, "\n") + "\n"
	if diff := cmp.Diff(wantEnabled, string(gotEnabled)); diff != "" {
		t.Errorf("sshd_config after enable diff (-want +got):\n%s", diff)
	}

	// OS Login directories (including google-users.d) are still created.
	if err := createOSLoginDirs(t.Context(), dirs); err != nil {
		t.Fatalf("createOSLoginDirs(ctx, %v) = %v, want nil", dirs, err)
	}
	for _, dir := range dirs {
		if !utils.FileExists(dir, utils.TypeDir) {
			t.Errorf("createOSLoginDirs(ctx, %v) did not create dir %q", dirs, dir)
		}
	}

	// Enable 2FA: Match User sa_* stays in the bottom block after Port 22 without Include.
	if err := writeSSHConfig(sshdPath, true, true, false, false, ubuntu1804); err != nil {
		t.Fatalf("writeSSHConfig(%q, enable+2fa) = %v, want nil", sshdPath, err)
	}
	got2FA, err := os.ReadFile(sshdPath)
	if err != nil {
		t.Fatalf("os.ReadFile(%q) after 2FA failed: %v", sshdPath, err)
	}
	want2FA := strings.Join([]string{
		googleBlockStart,
		"TrustedUserCAKeys " + sshtrustedca.DefaultPipePath,
		"AuthorizedPrincipalsCommand /usr/bin/google_authorized_principals %u %k",
		"AuthorizedPrincipalsCommandUser root",
		"AuthorizedKeysCommand /usr/bin/google_authorized_keys",
		"AuthorizedKeysCommandUser root",
		"AuthenticationMethods publickey,keyboard-interactive",
		"ChallengeResponseAuthentication yes",
		googleBlockEnd,
		"Port 22",
		googleBlockStart,
		"Match User sa_*",
		"       AuthenticationMethods publickey",
		googleBlockEnd,
	}, "\n") + "\n"
	if diff := cmp.Diff(want2FA, string(got2FA)); diff != "" {
		t.Errorf("sshd_config after 2FA diff (-want +got):\n%s", diff)
	}

	// Disable OS Login: rolls back cleanly to original config.
	if err := writeSSHConfig(sshdPath, false, false, false, false, ubuntu1804); err != nil {
		t.Fatalf("writeSSHConfig(%q, disable) = %v, want nil", sshdPath, err)
	}
	gotDisabled, err := os.ReadFile(sshdPath)
	if err != nil {
		t.Fatalf("os.ReadFile(%q) after disable failed: %v", sshdPath, err)
	}
	if diff := cmp.Diff("Port 22\n", string(gotDisabled)); diff != "" {
		t.Errorf("sshd_config after disable diff (-want +got):\n%s", diff)
	}
}

func TestUpdatePAMsshdPamless(t *testing.T) {
	authOSLogin := "auth       [success=done perm_denied=die default=ignore] pam_oslogin_login.so"
	authGroup := "auth       [default=ignore] pam_group.so"
	sessionHomeDir := "session    [success=ok default=ignore] pam_mkhomedir.so"

	var tests = []struct {
		contents, want    []string
		enable, twofactor bool
	}{
		{
			contents: []string{
				"line1",
				"line2",
			},
			want: []string{
				googleBlockStart,
				authOSLogin,
				authGroup,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				sessionHomeDir,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: true,
		},
		{
			contents: []string{
				"line1",
				"line2",
			},
			want: []string{
				googleBlockStart,
				authGroup,
				googleBlockEnd,
				"line1",
				"line2",
				googleBlockStart,
				sessionHomeDir,
				googleBlockEnd,
			},
			enable:    true,
			twofactor: false,
		},
		{
			contents: []string{
				googleBlockStart,
				"line1",
				googleBlockEnd,
				"line2",
				googleBlockStart,
				"line3",
				googleBlockEnd,
			},
			want: []string{
				"line2",
			},
			enable:    false,
			twofactor: true,
		},
	}

	for idx, tt := range tests {
		t.Run(fmt.Sprintf("test-%d", idx), func(t *testing.T) {
			contents := strings.Join(tt.contents, "\n") + "\n"
			want := strings.Join(tt.want, "\n") + "\n"

			if res := updatePAMsshdPamless(contents, tt.enable, tt.twofactor); res != want {
				t.Errorf("want:\n%v\ngot:\n%v\n", want, res)
			}
		})
	}
}

func TestUpdateGroupConf(t *testing.T) {
	config := "sshd;*;*;Al0000-2400;video"

	var tests = []struct {
		contents, want []string
		enable         bool
	}{
		{
			contents: []string{
				"line1",
				"line2",
			},
			want: []string{
				"line1",
				"line2",
				googleComment,
				config,
			},
			enable: true,
		},
		{
			contents: []string{
				"line1",
				"line2",
			},
			want: []string{
				"line1",
				"line2",
			},
			enable: false,
		},
		{
			contents: []string{
				"line1",
				"line2",
				googleComment,
				"line3", // not the right line
			},
			want: []string{
				"line1",
				"line2",
				googleComment,
				config,
			},
			enable: true,
		},
		{
			contents: []string{
				"line1",
				"line2",
				googleComment,
				"line3",
			},
			want: []string{
				"line1",
				"line2",
			},
			enable: false,
		},
	}

	for idx, tt := range tests {
		contents := strings.Join(tt.contents, "\n") + "\n"
		want := strings.Join(tt.want, "\n") + "\n"

		if res := updateGroupConf(contents, tt.enable); res != want {
			t.Errorf("test %v\nwant:\n%v\ngot:\n%v\n", idx, want, res)
		}
	}
}

func TestGetOSLoginEnabled(t *testing.T) {
	var tests = []struct {
		md                                string
		enable, twofactor, skey, reqCerts bool
	}{
		{
			md:        `{"instance": {"attributes": {"enable-oslogin": "true", "enable-oslogin-2fa": "true"}}}`,
			enable:    true,
			twofactor: true,
			skey:      false,
			reqCerts:  false,
		},
		{
			md:        `{"project": {"attributes": {"enable-oslogin": "true", "enable-oslogin-2fa": "true", "enable-oslogin-certificates": "true"}}}`,
			enable:    true,
			twofactor: true,
			skey:      false,
			reqCerts:  true,
		},
		{
			// Instance keys take precedence
			md:        `{"project": {"attributes": {"enable-oslogin": "false", "enable-oslogin-2fa": "false"}}, "instance": {"attributes": {"enable-oslogin": "true", "enable-oslogin-2fa": "true"}}}`,
			enable:    true,
			twofactor: true,
			skey:      false,
			reqCerts:  false,
		},
		{
			// Instance keys take precedence
			md:        `{"project": {"attributes": {"enable-oslogin": "true", "enable-oslogin-2fa": "true"}}, "instance": {"attributes": {"enable-oslogin": "false", "enable-oslogin-2fa": "false"}}}`,
			enable:    false,
			twofactor: false,
			skey:      false,
			reqCerts:  false,
		},
		{
			// Handle weird values
			md:        `{"instance": {"attributes": {"enable-oslogin": "TRUE", "enable-oslogin-2fa": "foobar"}}}`,
			enable:    true,
			twofactor: false,
			skey:      false,
			reqCerts:  false,
		},
		{
			// Mixed test
			md:        `{"project": {"attributes": {"enable-oslogin": "true", "enable-oslogin-2fa": "true"}}, "instance": {"attributes": {"enable-oslogin-2fa": "false"}}}`,
			enable:    true,
			twofactor: false,
			skey:      false,
			reqCerts:  false,
		},
		{
			// Skey test
			md:        `{"instance": {"attributes": {"enable-oslogin": "true", "enable-oslogin-2fa": "true", "enable-oslogin-sk": "true"}}}`,
			enable:    true,
			twofactor: true,
			skey:      true,
			reqCerts:  false,
		},
		{
			// ReqCerts test
			md:        `{"instance": {"attributes": {"enable-oslogin": "true", "enable-oslogin-2fa": "true", "enable-oslogin-certificates": "true"}}}`,
			enable:    true,
			twofactor: true,
			skey:      false,
			reqCerts:  true,
		},
	}

	for idx, tt := range tests {
		var md metadata.Descriptor
		if err := json.Unmarshal([]byte(tt.md), &md); err != nil {
			t.Errorf("Failed to unmarshal metadata JSON for test %v: %v", idx, err)
		}
		enable, twofactor, skey, reqCerts := getOSLoginEnabled(&md)
		if enable != tt.enable || twofactor != tt.twofactor || skey != tt.skey || reqCerts != tt.reqCerts {
			t.Errorf("Test %v failed. Expected: %v/%v/%v/%v Got: %v/%v/%v/%v", idx, tt.enable, tt.twofactor, tt.skey, tt.reqCerts, enable, twofactor, skey, reqCerts)
		}
	}
}

func TestSetupUsrEtcOSLoginDirs(t *testing.T) {
	oldSles16Map := sles16Map
	oldOsinfoRead := osInfo
	t.Cleanup(func() {
		sles16Map = oldSles16Map
		osInfo = oldOsinfoRead
	})

	wantMap := map[string]string{
		"/usr/etc/ssh/sshd_config":     "/etc/ssh/sshd_config",
		"/usr/etc/nsswitch.conf":       "/etc/nsswitch.conf",
		"/usr/lib/pam.d/sshd":          "/etc/pam.d/sshd",
		"/usr/etc/security/group.conf": "/etc/security/group.conf",
	}
	if diff := cmp.Diff(wantMap, sles16Map); diff != "" {
		t.Fatalf("sles16Map unexpected diff (-want +got):\n%s", diff)
	}

	tests := []struct {
		name           string
		info           osinfo.OSInfo
		createSrc      bool
		createDst      bool
		dstContent     string
		dstShouldExist bool
		prevSetup      bool
	}{
		{
			name:           "debian12-no-copy",
			info:           osinfo.OSInfo{OS: "debian", Version: osinfo.Ver{Major: 12}},
			createSrc:      true,
			createDst:      false,
			dstShouldExist: false,
		},
		{
			name:           "sles15-no-copy",
			info:           osinfo.OSInfo{OS: "sles", Version: osinfo.Ver{Major: 15}},
			createSrc:      true,
			createDst:      false,
			dstShouldExist: false,
		},
		{
			name:           "opensuse15-no-copy",
			info:           osinfo.OSInfo{OS: "opensuse", Version: osinfo.Ver{Major: 15}},
			createSrc:      true,
			createDst:      false,
			dstShouldExist: false,
		},
		{
			name:           "sles16-copy",
			info:           osinfo.OSInfo{OS: "sles", Version: osinfo.Ver{Major: 16}},
			createSrc:      true,
			createDst:      false,
			dstShouldExist: true,
			dstContent:     "test",
		},
		{
			name:           "opensuse16-copy",
			info:           osinfo.OSInfo{OS: "opensuse", Version: osinfo.Ver{Major: 16}},
			createSrc:      true,
			createDst:      false,
			dstShouldExist: true,
			dstContent:     "test",
		},
		{
			name:           "sles16-no-copy-if-exists",
			info:           osinfo.OSInfo{OS: "sles", Version: osinfo.Ver{Major: 16}},
			createSrc:      false,
			createDst:      true,
			dstContent:     "exists",
			dstShouldExist: true,
		},
		{
			name:           "sles16-no-copy-if-already-setup",
			info:           osinfo.OSInfo{OS: "sles", Version: osinfo.Ver{Major: 16}},
			createSrc:      false,
			createDst:      true,
			dstContent:     "exists",
			dstShouldExist: true,
			prevSetup:      true,
		},
		{
			name:           "sle-micro-no-copy",
			info:           osinfo.OSInfo{OS: "sle-micro", Version: osinfo.Ver{Major: 5}},
			createSrc:      true,
			createDst:      false,
			dstShouldExist: false,
		},
		{
			name:           "sl-micro-copy",
			info:           osinfo.OSInfo{OS: "sl-micro", Version: osinfo.Ver{Major: 6}},
			createSrc:      true,
			createDst:      false,
			dstShouldExist: true,
			dstContent:     "test",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usrDir := t.TempDir()
			etcDir := t.TempDir()
			src := filepath.Join(usrDir, "nsswitch.conf")
			dst := filepath.Join(etcDir, "nsswitch.conf")
			sles16Map = map[string]string{
				src: dst,
			}

			if err := os.MkdirAll(filepath.Dir(src), 0755); err != nil {
				t.Fatalf("Failed to create dir for %s: %v", src, err)
			}
			if tt.createSrc {
				if err := os.WriteFile(src, []byte("test"), 0644); err != nil {
					t.Fatalf("Failed to write to %s: %v", src, err)
				}
			}

			if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
				t.Fatalf("Failed to create dir for %s: %v", dst, err)
			}
			if tt.createDst {
				if err := os.WriteFile(dst, []byte(tt.dstContent), 0644); err != nil {
					t.Fatalf("Failed to write to %s: %v", dst, err)
				}
			}

			osInfo = tt.info

			if err := setupSles16OSLoginDirs(); err != nil {
				t.Fatalf("setupSles16OSLoginDirs() returned err: %v, want nil", err)
			}

			if got := utils.FileExists(dst, utils.TypeFile); got != tt.dstShouldExist {
				t.Errorf("Destination file %s exists: %t, want: %t", dst, got, tt.dstShouldExist)
			}
			if tt.dstShouldExist {
				got, err := os.ReadFile(dst)
				if err != nil {
					t.Fatalf("Failed to read destination file %s: %v", dst, err)
				}
				if string(got) != tt.dstContent {
					t.Errorf("Destination file %s content changed to %s, want %s", dst, string(got), tt.dstContent)
				}
			}
		})
	}
}
