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
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/cfg"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/events"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/events/sshtrustedca"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/osinfo"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/run"
	"github.com/GoogleCloudPlatform/guest-agent/google_guest_agent/sshca"
	"github.com/GoogleCloudPlatform/guest-agent/metadata"
	"github.com/GoogleCloudPlatform/guest-agent/utils"
	"github.com/GoogleCloudPlatform/guest-logging-go/logger"
)

const (
	defaultSSHDConfigPath     = "/etc/ssh/sshd_config"
	defaultNSSwitchConfigPath = "/etc/nsswitch.conf"
	defaultPAMConfigPath      = "/etc/pam.d/sshd"
	defaultGroupConfigPath    = "/etc/security/group.conf"

	// defaultGoogleSudoersDir stores per-user OS Login sudoers configs.
	defaultGoogleSudoersDir = "/var/google-sudoers.d"

	// defaultGoogleUsersDir stores per-user OS Login SSH configs.
	defaultGoogleUsersDir = "/var/google-users.d"

	// matchAllDirective closes any preceding Match block in sshd_config so
	// appended directives apply unconditionally.
	matchAllDirective = "Match all"

	// sourcePerUserConfigs is the sshd_config directive including user configs.
	sourcePerUserConfigs = "Include " + defaultGoogleUsersDir + "/*"

	// matchBlockIndent indents directives scoped under an sshd_config Match
	// block to match the existing 2FA Match User sa_* block.
	matchBlockIndent = "       "

	// OS IDs from /etc/os-release (or /etc/system-release) for distributions
	// whose older releases ship OpenSSH without sshd_config Include support.
	debianOSID       = "debian"
	ubuntuOSID       = "ubuntu"
	rhelOSID         = "rhel"
	centosOSID       = "centos"
	olOSID           = "ol"
	scientificOSID   = "scientific"
	rockyOSID        = "rocky"
	almalinuxOSID    = "almalinux"
	slesOSID         = "sles"
	slesSAPOSID      = "sles_sap"
	openSUSEOSID     = "opensuse"
	openSUSELeapOSID = "opensuse-leap"

	// centosLinuxPrettyNamePrefix matches /etc/os-release PRETTY_NAME for
	// CentOS Linux (e.g. "CentOS Linux 8 (Core)" on 8.0-8.2 and
	// "CentOS Linux 8" on 8.3-8.5), distinct from "CentOS Stream 8".
	centosLinuxPrettyNamePrefix = "CentOS Linux"

	// Version thresholds for sshd_config Include support:
	//   - Debian: 11 (Bullseye) ships OpenSSH 8.4p1 (Debian 10 ships 7.9p1).
	//   - Ubuntu: 20.04 (Focal) ships OpenSSH 8.2p1 (18.04 ships 7.6p1).
	//   - Enterprise Linux: EL 8.6 and CentOS Stream 8 backport Include to
	//     OpenSSH 8.0p1-12+ (RHBZ#1926103, RHSA-2022:2013; EL 8.0 ships 7.8p1,
	//     EL 8.1-8.5 and CentOS Linux 8 (EOL at 8.5) ship <= 8.0p1-10 without
	//     Include, EL7 ships 7.4p1).
	//   - SLES / openSUSE Leap: 15 SP3 / 15.3 ships OpenSSH 8.4p1 (15 GA-SP2 and
	//     15.0-15.2 ship 7.6p1-8.1p1; SLES 12 and Leap 42.x ship <= 7.2p2).
	debianMinSSHDIncludeMajor = 11
	ubuntuMinSSHDIncludeMajor = 20
	elMinSSHDIncludeMajor     = 8
	el8MinSSHDIncludeMinor    = 6
	slesMinSSHDIncludeMajor   = 15
	sles15MinSSHDIncludeMinor = 3
	openSUSELeapLegacyMajor   = 42
)

var (
	googleComment    = "# Added by Google Compute Engine OS Login."
	googleBlockStart = "#### Google OS Login control. Do not edit this section. ####"
	googleBlockEnd   = "#### End Google OS Login control section. ####"
	trustedCAWatcher events.Watcher

	// deprecatedConfigDirectives contains a list of configuration directives (or lines)
	// that we no longer support and should not be considered for updated versions of a
	// given configuration file.
	deprecatedConfigDirectives = map[string][]string{
		"/etc/pam.d/su": {"account    [success=bad ignore=ignore] pam_oslogin_login.so"},
	}

	// sles16Map contains mapping of files to be copied from /usr to /etc for SLES 16.
	sles16Map = map[string]string{
		"/usr/etc/ssh/sshd_config":     defaultSSHDConfigPath,
		"/usr/etc/nsswitch.conf":       defaultNSSwitchConfigPath,
		"/usr/lib/pam.d/sshd":          defaultPAMConfigPath,
		"/usr/etc/security/group.conf": defaultGroupConfigPath,
	}
)

type osloginMgr struct{}

// We also read project keys first, letting instance-level keys take
// precedence.
func getOSLoginEnabled(md *metadata.Descriptor) (bool, bool, bool, bool) {
	var enable bool
	if md.Project.Attributes.EnableOSLogin != nil {
		enable = *md.Project.Attributes.EnableOSLogin
	}
	if md.Instance.Attributes.EnableOSLogin != nil {
		enable = *md.Instance.Attributes.EnableOSLogin
	}
	var twofactor bool
	if md.Project.Attributes.TwoFactor != nil {
		twofactor = *md.Project.Attributes.TwoFactor
	}
	if md.Instance.Attributes.TwoFactor != nil {
		twofactor = *md.Instance.Attributes.TwoFactor
	}
	var skey bool
	if md.Project.Attributes.SecurityKey != nil {
		skey = *md.Project.Attributes.SecurityKey
	}
	if md.Instance.Attributes.SecurityKey != nil {
		skey = *md.Instance.Attributes.SecurityKey
	}
	var reqCerts bool
	if md.Project.Attributes.RequireCerts != nil {
		reqCerts = *md.Project.Attributes.RequireCerts
	}
	if md.Instance.Attributes.RequireCerts != nil {
		reqCerts = *md.Instance.Attributes.RequireCerts
	}
	return enable, twofactor, skey, reqCerts
}

func enableDisableOSLoginCertAuth(ctx context.Context) error {
	if newMetadata == nil {
		logger.Infof("Could not enable/disable OSLogin Cert Auth, metadata is not initialized.")
		return nil
	}

	eventManager := events.Get()
	osLoginEnabled, _, _, _ := getOSLoginEnabled(newMetadata)
	if osLoginEnabled {
		if trustedCAWatcher == nil {
			trustedCAWatcher = sshtrustedca.New(sshtrustedca.DefaultPipePath)
			if err := eventManager.AddWatcher(ctx, trustedCAWatcher); err != nil {
				return err
			}
			sshca.Init()
		}
	}

	return nil
}

func (o *osloginMgr) Diff(ctx context.Context) (bool, error) {
	oldEnable, oldTwoFactor, oldSkey, oldReqCerts := getOSLoginEnabled(oldMetadata)
	enable, twofactor, skey, reqCerts := getOSLoginEnabled(newMetadata)
	return oldMetadata.Project.ProjectID == "" ||
		// True on first run or if any value has changed.
		(oldTwoFactor != twofactor) ||
		(oldEnable != enable) ||
		(oldSkey != skey) ||
		(oldReqCerts != reqCerts), nil
}

func (o *osloginMgr) Timeout(ctx context.Context) (bool, error) {
	return false, nil
}

func (o *osloginMgr) Disabled(ctx context.Context) (bool, error) {
	return runtime.GOOS == "windows", nil
}

func setupSles16OSLoginDirs() error {
	isSles16 := strings.Contains(osInfo.OS, "sles") || strings.Contains(osInfo.OS, "opensuse")
	isSLMicro := strings.Contains(osInfo.OS, "sl-micro")
	if !((isSles16 && osInfo.Version.Major == 16) || isSLMicro) {
		logger.Infof("Skipping OSLogin SLES 16 specific setup on %q %d", osInfo.OS, osInfo.Version.Major)
		return nil
	}

	for k, v := range sles16Map {
		if utils.FileExists(v, utils.TypeFile) {
			logger.Infof("File %q already exists, skipping copy from %q", v, k)
			continue
		}

		logger.Infof("Copying file %q -> %q", k, v)
		if err := utils.CopyFile(k, v, 0644); err != nil {
			return fmt.Errorf("failed to copy %q -> %q: %w", k, v, err)
		}
	}

	return nil
}

func (o *osloginMgr) Set(ctx context.Context) error {
	// We need to know if it was previously enabled for the clearing of
	// metadata-based SSH keys.
	oldEnable, _, _, _ := getOSLoginEnabled(oldMetadata)
	enable, twofactor, skey, reqCerts := getOSLoginEnabled(newMetadata)

	cleanupDeprecatedDirectives()

	if enable && !oldEnable {
		logger.Infof("Enabling OS Login")
		newMetadata.Instance.Attributes.SSHKeys = nil
		newMetadata.Project.Attributes.SSHKeys = nil
		setupSles16OSLoginDirs()
		(&accountsMgr{}).Set(ctx)
	} else if !enable && oldEnable {
		logger.Infof("Disabling OS Login")
	} else {
		logger.Infof("Not enabling or disabling OS Login; enablement state is already as desired: %v", enable)
		// Idea: could we simply return early here, if there's really nothing to do?
	}

	logger.Debugf("Updating SSH config...")
	if err := writeSSHConfig(defaultSSHDConfigPath, enable, twofactor, skey, reqCerts, osInfo); err != nil {
		logger.Errorf("Error updating SSH config: %v.", err)
	}

	logger.Debugf("Updating NSS config...")
	if err := writeNSSwitchConfig(enable); err != nil {
		logger.Errorf("Error updating NSS config: %v.", err)
	}

	logger.Debugf("Updating PAM config...")
	if err := writePAMConfig(enable, twofactor); err != nil {
		logger.Errorf("Error updating PAM config: %v.", err)
	}

	logger.Debugf("Updating group.conf...")
	if err := writeGroupConf(enable); err != nil {
		logger.Errorf("Error updating group.conf: %v.", err)
	}

	for _, svc := range []string{"nscd", "unscd", "systemd-logind", "cron", "crond"} {
		// These services should be restarted if running
		logger.Debugf("systemctl try-restart %s, if it exists", svc)
		if err := systemctlTryRestart(ctx, svc); err != nil {
			logger.Errorf("Error restarting service: %v.", err)
		}
	}

	// SSH should be started if not running, reloaded otherwise.
	for _, svc := range []string{"ssh", "sshd"} {
		logger.Debugf("systemctl reload-or-restart %s, if it exists", svc)
		if err := systemctlReloadOrRestart(ctx, svc); err != nil {
			logger.Errorf("Error reloading service: %v.", err)
		}
	}

	now := fmt.Sprintf("%d", time.Now().Unix())
	mdsClient.WriteGuestAttributes(ctx, "guest-agent/sshable", now)

	if enable {
		logger.Debugf("Creating OS Login dirs, if needed...")
		if err := createOSLoginDirs(ctx, []string{defaultGoogleSudoersDir, defaultGoogleUsersDir}); err != nil {
			logger.Errorf("Error creating OS Login directory: %v.", err)
		}

		logger.Debugf("Creating OS Login sudoers config, if needed...")
		if err := createOSLoginSudoersFile(); err != nil {
			logger.Errorf("Error creating OS Login sudoers file: %v.", err)
		}

		// Refresh the NSS cache asynchronously; this can take a while and shouldn't block.
		go func() {
			logger.Debugf("Starting OS Login NSS cache fill asynchronously...")
			if err := run.Quiet(ctx, "google_oslogin_nss_cache"); err != nil {
				logger.Errorf("Error updating NSS cache: %v.", err)
			}
		}()
	}

	return nil
}

func cleanupDeprecatedLines(fpath string, directives []string) error {
	// If the file doesn't exist don't even try updating it.
	stat, err := os.Stat(fpath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to stat config file: %+v", err)
	}

	data, err := os.ReadFile(fpath)
	if err != nil {
		return fmt.Errorf("failed to read file: %+v", err)
	}

	var updatedLines []string
	var totalLines int

	for _, line := range strings.Split(string(data), "\n") {
		if !slices.Contains(directives, line) {
			updatedLines = append(updatedLines, line)
		}
		totalLines++
	}

	// Don't attempt to update the config file if no lines werer removed/avoided.
	if totalLines == len(updatedLines) {
		return nil
	}

	err = os.WriteFile(fpath, []byte(strings.Join(updatedLines, "\n")+"\n"), stat.Mode())
	if err != nil {
		return fmt.Errorf("failed to update deprecated configuration directives: %+v", err)
	}

	return nil
}

// cleanupDeprecatedDirectives checks if a given configuration line is an old
// configuration that was deprecated and we should not consider it for the updated
// version.
func cleanupDeprecatedDirectives() {
	for k, v := range deprecatedConfigDirectives {
		if err := cleanupDeprecatedLines(k, v); err != nil {
			logger.Errorf("failed to clean up deprecated directives: %+v", err)
		}
	}
}

func filterGoogleLines(contents string) []string {
	var isgoogle, isgoogleblock bool
	var filtered []string
	for _, line := range strings.Split(contents, "\n") {
		switch {
		case strings.Contains(line, googleComment) && !isgoogleblock:
			isgoogle = true
		case strings.Contains(line, googleBlockEnd):
			isgoogleblock = false
			isgoogle = false
		case isgoogleblock, strings.Contains(line, googleBlockStart):
			isgoogleblock = true
		case isgoogle:
			isgoogle = false
		default:
			filtered = append(filtered, line)
		}
	}
	// Unix text files should end with a final "\n"
	// which strings.Split will account for with a terminal ""
	// so we remove that here, to avoid adding more empty lines.
	// But we can't assume that every file does end in a newline,
	// so only remove it if it's empty as expected.
	if len(filtered) > 0 && filtered[len(filtered)-1] == "" {
		filtered = filtered[:len(filtered)-1]
	}
	return filtered
}

func writeConfigFile(path, contents string) error {
	logger.Debugf("writing %s", path)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0777)
	if err != nil {
		return err
	}
	defer closeFile(file)
	file.WriteString(contents)
	return nil
}

// supportsSSHDInclude reports whether the OS ships an OpenSSH daemon that
// supports the sshd_config Include directive. Older distributions predate
// sshd_config Include support (added in OpenSSH 8.2, with a backport in
// EL 8.6's OpenSSH 8.0p1-13.el8 via RHBZ#1926103) and fail to start sshd if
// Include is present:
//   - Debian < 11 (e.g. Debian 9 with OpenSSH 7.4p1, Debian 10 with OpenSSH
//     7.9p1)
//   - Ubuntu < 20.04 (e.g. 16.04 Xenial with OpenSSH 7.2p2, 18.04 Bionic with
//     OpenSSH 7.6p1)
//   - Enterprise Linux < 8.6 and CentOS Linux 8 (rhel, centos, ol, scientific,
//     rocky, almalinux; e.g. EL7 with OpenSSH 7.4p1, EL 8.0 with 7.8p1,
//     EL 8.1-8.5 and CentOS Linux 8 (EOL at 8.5, whereas CentOS Stream 8
//     received the backport) with OpenSSH 8.0p1 prior to 8.0p1-12 / RHBZ#1926103)
//   - SLES < 15.3 and openSUSE Leap < 15.3 (sles, sles_sap, opensuse,
//     opensuse-leap; e.g. SLES 12 SP5 and Leap 42.3 with OpenSSH 7.2p2,
//     SLES 15 GA-SP2 and Leap 15.0-15.2 with OpenSSH 7.6p1-8.1p1)
//
// Security trade-off: omitting `Include /var/google-users.d/*` on these older
// OS releases is intentional for compatibility. Without Include, sshd does not
// load per-user `/var/google-users.d/$USER` configs (`AuthorizedKeysFile
// /dev/null`), leaving `~/.ssh/authorized_keys` active for OS Login users on
// those EOL hosts. Setting `AuthorizedKeysFile /dev/null` globally in
// headerBlock is not possible because `~/.ssh/authorized_keys` must remain
// functional for local (non-OS Login) accounts.
//
// Note: `/var/google-users.d/$USER` files continue to be written so an in-place
// upgrade to a newer OS enforces them once Include is added.
func supportsSSHDInclude(info osinfo.OSInfo) bool {
	// osinfo.Get() leaves Major == 0 when VERSION_ID is missing or fails to
	// parse; keep Include enabled in that case to fail closed and preserve
	// per-user AuthorizedKeysFile /dev/null enforcement.
	if info.Version.Major == 0 {
		return true
	}
	switch info.OS {
	case debianOSID:
		return info.Version.Major >= debianMinSSHDIncludeMajor
	case ubuntuOSID:
		return info.Version.Major >= ubuntuMinSSHDIncludeMajor
	case rhelOSID, centosOSID, olOSID, scientificOSID, rockyOSID, almalinuxOSID:
		if info.Version.Major == elMinSSHDIncludeMajor {
			// CentOS Linux 8 reached EOL at 8.5 before the Include backport, but
			// /etc/os-release reports ID="centos" and VERSION_ID="8" (Length == 1).
			// Match by prefix to cover both "CentOS Linux 8 (Core)" (8.0-8.2) and
			// "CentOS Linux 8" (8.3-8.5); CentOS Stream 8 reports
			// PRETTY_NAME="CentOS Stream 8" and received the backport.
			if info.OS == centosOSID && strings.HasPrefix(info.PrettyName, centosLinuxPrettyNamePrefix) {
				return false
			}
			// Other minorless EL 8 inputs (including CentOS Stream 8, which
			// reports VERSION_ID="8" with Length == 1) fail closed when the
			// minor version is absent.
			if info.Version.Length > 1 {
				return info.Version.Minor >= el8MinSSHDIncludeMinor
			}
			return true
		}
		return info.Version.Major > elMinSSHDIncludeMajor
	case slesOSID, slesSAPOSID, openSUSEOSID, openSUSELeapOSID:
		// openSUSE Leap 42.x preceded 15.0 (based on SLES 12, OpenSSH <= 7.2p2)
		// and reported ID=opensuse before Leap 15.0 switched to ID=opensuse-leap.
		if info.OS == openSUSEOSID && info.Version.Major == openSUSELeapLegacyMajor {
			return false
		}
		if info.Version.Major == slesMinSSHDIncludeMajor {
			return info.Version.Minor >= sles15MinSSHDIncludeMinor
		}
		return info.Version.Major > slesMinSSHDIncludeMajor
	default:
		return true
	}
}

// osVersionString returns info.VersionID when populated (preserving
// zero-padded values such as Ubuntu's "18.04"), falling back to
// info.Version.String().
func osVersionString(info osinfo.OSInfo) string {
	if info.VersionID != "" {
		return info.VersionID
	}
	return info.Version.String()
}

func updateSSHConfig(sshConfig string, enable, twofactor, skey, reqCerts bool, info osinfo.OSInfo) string {
	// TODO: this feels like a case for a text/template
	challengeResponseEnable := "ChallengeResponseAuthentication yes"
	authorizedKeysCommand := "AuthorizedKeysCommand /usr/bin/google_authorized_keys"
	if skey {
		authorizedKeysCommand = "AuthorizedKeysCommand /usr/bin/google_authorized_keys_sk"
	}
	if runtime.GOOS == "freebsd" {
		authorizedKeysCommand = "AuthorizedKeysCommand /usr/local/bin/google_authorized_keys"
		if skey {
			authorizedKeysCommand = "AuthorizedKeysCommand /usr/local/bin/google_authorized_keys_sk"
		}
	}
	authorizedKeysUser := "AuthorizedKeysCommandUser root"

	// Certificate based authentication.
	authorizedPrincipalsCommand := "AuthorizedPrincipalsCommand /usr/bin/google_authorized_principals %u %k"
	authorizedPrincipalsUser := "AuthorizedPrincipalsCommandUser root"
	trustedUserCAKeys := "TrustedUserCAKeys " + sshtrustedca.DefaultPipePath

	twoFactorAuthMethods := "AuthenticationMethods publickey,keyboard-interactive"
	if (info.OS == rhelOSID || info.OS == centosOSID) && info.Version.Major == 6 {
		authorizedKeysUser = "AuthorizedKeysCommandRunAs root"
		twoFactorAuthMethods = "RequiredAuthentications2 publickey,keyboard-interactive"
	}
	matchblock1 := `Match User sa_*`
	matchblock2 := `       AuthenticationMethods publickey`

	filtered := filterGoogleLines(string(sshConfig))

	if enable {
		headerBlock := []string{googleBlockStart}
		// Metadata overrides the config file.
		if reqCerts && !skey {
			headerBlock = append(headerBlock, trustedUserCAKeys, authorizedPrincipalsCommand, authorizedPrincipalsUser)
		} else {
			if cfg.Get().OSLogin.CertAuthentication && !skey {
				headerBlock = append(headerBlock, trustedUserCAKeys, authorizedPrincipalsCommand, authorizedPrincipalsUser)
			}
			headerBlock = append(headerBlock, authorizedKeysCommand, authorizedKeysUser)
		}
		if twofactor {
			headerBlock = append(headerBlock, twoFactorAuthMethods, challengeResponseEnable)
		}
		headerBlock = append(headerBlock, googleBlockEnd)

		// Put the header block ahead of the user's existing config.
		filtered = append(headerBlock, filtered...)

		// Start a footer block for Match blocks, including per-user configs from
		// /var/google-users.d and the exception for service accounts when 2FA is enabled.
		var footerBlock []string
		if supportsSSHDInclude(info) {
			// Close any preceding administrator Match block so the Include below
			// is not conditionally scoped to it.
			footerBlock = append(footerBlock, matchAllDirective, matchBlockIndent+sourcePerUserConfigs)
		} else {
			// Intentionally omit Include on older OSes (Debian < 11, Ubuntu < 20.04,
			// EL < 8.6 / CentOS Linux 8, SLES/openSUSE Leap < 15.3) whose OpenSSH
			// lacks Include support. We cannot emit AuthorizedKeysFile /dev/null
			// globally in headerBlock because ~/.ssh/authorized_keys must still work
			// for local non-OS Login accounts.
			logger.Warningf("Skipping sshd_config %q on %s %s because this OS release ships an OpenSSH daemon without Include support; per-user AuthorizedKeysFile restrictions are not enforced on this OS.", sourcePerUserConfigs, info.OS, osVersionString(info))
		}
		if twofactor {
			footerBlock = append(footerBlock, matchblock1, matchblock2)
		}
		if len(footerBlock) > 0 {
			filtered = append(filtered, googleBlockStart)
			filtered = append(filtered, footerBlock...)
			filtered = append(filtered, googleBlockEnd)
		}
	}

	return strings.Join(filtered, "\n") + "\n"
}

func writeSSHConfig(path string, enable, twofactor, skey, reqCerts bool, info osinfo.OSInfo) error {
	sshConfig, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	proposed := updateSSHConfig(string(sshConfig), enable, twofactor, skey, reqCerts, info)
	if proposed == string(sshConfig) {
		return nil
	}
	return writeConfigFile(path, proposed)
}

func updateNSSwitchConfig(nsswitch string, enable bool) string {
	oslogin := " cache_oslogin oslogin"

	var filtered []string
	for _, line := range strings.Split(string(nsswitch), "\n") {
		if strings.HasPrefix(line, "passwd:") || strings.HasPrefix(line, "group:") {
			present := strings.Contains(line, "oslogin")
			if enable && !present {
				line += oslogin
			} else if !enable && present {
				line = strings.Replace(line, oslogin, "", 1)
			}

			if runtime.GOOS == "freebsd" {
				line = strings.Replace(line, "compat", "files", 1)
			}
		}
		filtered = append(filtered, line)
	}
	// No trailing "\n" here because `filtered` will include an empty element at the end to account for it.
	return strings.Join(filtered, "\n")
}

func writeNSSwitchConfig(enable bool) error {
	logger.Debugf("Reading NSSwitch config file...")
	nsswitch, err := os.ReadFile("/etc/nsswitch.conf")
	if err != nil {
		logger.Warningf("Error reading NSSwitch config file: %v", err)
		return err
	}
	proposed := updateNSSwitchConfig(string(nsswitch), enable)
	if proposed == string(nsswitch) {
		logger.Debugf("NSSwitch config file is as expected. No changes needed.")
		return nil
	}
	if enable {
		logger.Debugf("Editing NSSwitch config file to enable OS Login.")
	} else {
		logger.Debugf("Editing NSSwitch config file to disable OS Login.")
	}
	return writeConfigFile("/etc/nsswitch.conf", proposed)
}

func updatePAMsshdPamless(pamsshd string, enable, twofactor bool) string {
	authOSLogin := "auth       [success=done perm_denied=die default=ignore] pam_oslogin_login.so"
	authGroup := "auth       [default=ignore] pam_group.so"
	sessionHomeDir := "session    [success=ok default=ignore] pam_mkhomedir.so"

	if runtime.GOOS == "freebsd" {
		authOSLogin = "auth       optional pam_oslogin_login.so"
		authGroup = "auth       optional pam_group.so"
		sessionHomeDir = "session    optional pam_mkhomedir.so"
	}

	filtered := filterGoogleLines(string(pamsshd))
	if enable {
		topOfFile := []string{googleBlockStart}
		if twofactor {
			topOfFile = append(topOfFile, authOSLogin)
		}
		topOfFile = append(topOfFile, authGroup, googleBlockEnd)
		bottomOfFile := []string{googleBlockStart, sessionHomeDir, googleBlockEnd}
		filtered = append(topOfFile, filtered...)
		filtered = append(filtered, bottomOfFile...)
	}
	return strings.Join(filtered, "\n") + "\n"
}

func writePAMConfig(enable, twofactor bool) error {
	pamsshd, err := os.ReadFile("/etc/pam.d/sshd")
	if err != nil {
		return err
	}

	proposed := updatePAMsshdPamless(string(pamsshd), enable, twofactor)
	if proposed != string(pamsshd) {
		if err := writeConfigFile("/etc/pam.d/sshd", proposed); err != nil {
			return err
		}
	}

	return nil
}

func updateGroupConf(groupconf string, enable bool) string {
	config := "sshd;*;*;Al0000-2400;video"

	filtered := filterGoogleLines(groupconf)
	if enable {
		filtered = append(filtered, []string{googleComment, config}...)
	}

	return strings.Join(filtered, "\n") + "\n"
}

func writeGroupConf(enable bool) error {
	groupconf, err := os.ReadFile("/etc/security/group.conf")
	if err != nil {
		return err
	}
	proposed := updateGroupConf(string(groupconf), enable)
	if proposed != string(groupconf) {
		if err := writeConfigFile("/etc/security/group.conf", proposed); err != nil {
			return err
		}
	}
	return nil
}

// Creates necessary OS Login directories if they don't exist.
func createOSLoginDirs(ctx context.Context, dirs []string) error {
	restorecon, restoreconerr := exec.LookPath("restorecon")

	for _, dir := range dirs {
		err := os.Mkdir(dir, 0750)
		if err != nil {
			if os.IsExist(err) {
				// Double-check permissions.
				s, err := os.Stat(dir)
				if err != nil {
					return err
				}
				// Set permissions to rwxr-x---.
				if s.Mode() != 0750 {
					if err := os.Chmod(dir, 0750); err != nil {
						return err
					}
				}
			} else {
				return err
			}
		}
		if restoreconerr == nil {
			run.Quiet(ctx, restorecon, dir)
		}
	}
	return nil
}

func createOSLoginSudoersFile() error {
	osloginSudoers := "/etc/sudoers.d/google-oslogin"
	if runtime.GOOS == "freebsd" {
		osloginSudoers = "/usr/local" + osloginSudoers
	}
	sudoFile, err := os.OpenFile(osloginSudoers, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0440)
	if err != nil {
		if os.IsExist(err) {
			return nil
		}
		return err
	}
	fmt.Fprintf(sudoFile, "#includedir %s\n", defaultGoogleSudoersDir)
	return sudoFile.Close()
}

// systemctlTryRestart tries to restart a systemd service if it is already
// running. Stopped services will be ignored.
func systemctlTryRestart(ctx context.Context, servicename string) error {
	if !systemctlUnitExists(ctx, servicename) {
		return nil
	}
	return run.Quiet(ctx, "systemctl", "try-restart", servicename+".service")
}

// systemctlReloadOrRestart tries to reload a running systemd service if
// supported, restart otherwise. Stopped services will be started.
func systemctlReloadOrRestart(ctx context.Context, servicename string) error {
	if !systemctlUnitExists(ctx, servicename) {
		return nil
	}
	return run.Quiet(ctx, "systemctl", "reload-or-restart", servicename+".service")
}

// systemctlStart tries to start a stopped systemd service. Started services
// will be ignored.
func systemctlStart(ctx context.Context, servicename string) error {
	if !systemctlUnitExists(ctx, servicename) {
		return nil
	}
	return run.Quiet(ctx, "systemctl", "start", servicename+".service")
}

func systemctlUnitExists(ctx context.Context, servicename string) bool {
	res := run.WithOutput(ctx, "systemctl", "list-units", "--all", servicename+".service")
	return !strings.Contains(res.StdOut, "0 loaded units listed")
}
