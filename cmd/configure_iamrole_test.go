package cmd

import (
	"regexp"
	"strings"
	"testing"
)

// iamRoleModeSpellings lists every mode value that must select the IAM role
// mode: the documented name, the legacy name kept for existing profiles, and
// case/whitespace variants.
var iamRoleModeSpellings = []string{
	"iamrole", "IamRole", " IAMROLE ",
	"ramrolearn", "RamRoleArn",
}

// hiddenModeNamePattern matches mode names that must not be shown to users: the
// legacy ramrolearn and the never-released iamroletrn.
var hiddenModeNamePattern = regexp.MustCompile(`(?i)ramrolearn|iamroletrn`)

func TestNormalizeProfileMode(t *testing.T) {
	for _, mode := range iamRoleModeSpellings {
		if got := normalizeProfileMode(mode); got != ModeIamRole {
			t.Errorf("normalizeProfileMode(%q) = %q, want %q", mode, got, ModeIamRole)
		}
	}
	for mode, want := range map[string]string{
		"":              "",
		"AK":            ModeAK,
		" SSO ":         ModeSSO,
		"console-login": ModeConsoleLogin,
		"OIDC":          ModeOIDC,
		"EcsRole":       ModeEcsRole,
		"iamroletrn":    "iamroletrn",
	} {
		if got := normalizeProfileMode(mode); got != want {
			t.Errorf("normalizeProfileMode(%q) = %q, want %q", mode, got, want)
		}
	}
}

func TestValidateProfileModeAcceptsIamRoleSpellings(t *testing.T) {
	var firstErr string
	for _, mode := range iamRoleModeSpellings {
		valid := &Profile{Name: "role", Mode: mode, AccessKey: "ak", SecretKey: "sk", RoleName: "role", AccountId: "2100000000"}
		if err := validateProfileMode(valid); err != nil {
			t.Fatalf("mode %q should be valid, got %v", mode, err)
		}

		missing := *valid
		missing.AccountId = ""
		err := validateProfileMode(&missing)
		if err == nil {
			t.Fatalf("mode %q should require --account-id", mode)
		}
		msg := err.Error()
		if !strings.Contains(msg, `"iamrole"`) || !strings.Contains(msg, "--account-id") {
			t.Fatalf("mode %q: error %q should name iamrole and --account-id", mode, msg)
		}
		if firstErr == "" {
			firstErr = msg
		} else if msg != firstErr {
			t.Fatalf("mode %q: error %q differs from %q", mode, msg, firstErr)
		}
	}
}

func TestValidateProfileModeUnsupportedListsOnlyIamRole(t *testing.T) {
	err := validateProfileMode(&Profile{Name: "bad", Mode: "bogus"})
	if err == nil {
		t.Fatal("expected unsupported mode error")
	}
	if !strings.Contains(err.Error(), "iamrole") || hiddenModeNamePattern.MatchString(err.Error()) {
		t.Fatalf("unsupported mode error should only list iamrole: %v", err)
	}
}

// iamroletrn was never released and must not be accepted as iamrole.
func TestValidateProfileModeRejectsIamRoleTrn(t *testing.T) {
	err := validateProfileMode(&Profile{Name: "role", Mode: "iamroletrn", AccessKey: "ak", SecretKey: "sk", RoleName: "role", AccountId: "2100000000"})
	if err == nil || !strings.Contains(err.Error(), "unsupported mode") {
		t.Fatalf("expected iamroletrn to be unsupported, got %v", err)
	}
}

// configure set stores the mode exactly as given, so a newer bp never rewrites a
// profile into a mode that older SDKs and Terraform providers cannot read.
func TestConfigureSetStoresIamRoleModeAsGiven(t *testing.T) {
	for _, mode := range []string{"iamrole", "RamRoleArn"} {
		t.Run(mode, func(t *testing.T) {
			dir := withTestConfigDir(t)
			resetProfileFlagsForTest(t)
			withTestCtxConfig(t, &Configure{Profiles: map[string]*Profile{}})

			setCmd := newConfigureSetCmd()
			setCmd.SetArgs([]string{
				"--profile", "role",
				"--mode", mode,
				"--region", "ap-southeast-1",
				"--access-key", "ak",
				"--secret-key", "sk",
				"--account-id", "2100000000",
				"--role-name", "AdminRole",
			})
			if err := setCmd.Execute(); err != nil {
				t.Fatalf("configure set --mode %s: %v", mode, err)
			}
			profile := readConfigFileAsMap(t, dir)["profiles"].(map[string]interface{})["role"].(map[string]interface{})
			if profile["mode"] != mode {
				t.Fatalf("mode = %v, want %q", profile["mode"], mode)
			}
		})
	}
}

func TestConfigureSetHelpDeclaresOnlyIamRole(t *testing.T) {
	resetProfileFlagsForTest(t)

	cmd := newConfigureSetCmd()
	var b strings.Builder
	cmd.SetOut(&b)
	cmd.SetErr(&b)
	cmd.SetArgs([]string{"--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("help execute: %v", err)
	}
	out := b.String()
	if !strings.Contains(out, "--mode iamrole ") {
		t.Fatalf("help output should show an iamrole example:\n%s", out)
	}
	if loc := hiddenModeNamePattern.FindString(out); loc != "" {
		t.Fatalf("help output should not mention mode %q:\n%s", loc, out)
	}
}

func TestDebugCredentialModeReportsIamRole(t *testing.T) {
	for _, mode := range iamRoleModeSpellings {
		if got := debugCredentialMode(&Profile{Mode: mode}); got != ModeIamRole {
			t.Errorf("debugCredentialMode(%q) = %q, want %q", mode, got, ModeIamRole)
		}
	}
}
