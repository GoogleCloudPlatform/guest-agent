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

package run

import (
	"context"
	"fmt"
	"os"
	"path"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// builds a set of data to be used in the tests
func buildDataContent(t *testing.T) string {
	t.Helper()
	rootDir := path.Join(t.TempDir(), fmt.Sprintf("%d", time.Now().UnixNano()))
	if err := os.MkdirAll(rootDir, 0744); err != nil {
		t.Fatalf("Failed to make test dir: %+v", err)
	}

	if err := os.WriteFile(path.Join(rootDir, "data"), []byte("random data"), 0644); err != nil {
		t.Fatalf("Failed to write test data: %+v", err)
	}

	return rootDir
}

func TestQuietSuccess(t *testing.T) {
	testDir := buildDataContent(t)
	tests := []string{
		"grep -R data " + testDir,
		"echo 'foobar' >> " + path.Join(testDir, "foobar"),
		"rm -Rf " + path.Join(testDir, "foobar"),
		"echo",
	}

	for _, curr := range tests {
		t.Run(curr, func(t *testing.T) {
			tokens := strings.Split(curr, " ")
			if err := Quiet(context.Background(), tokens[0], tokens[1:]...); err != nil {
				t.Errorf("run.Quiet(%s) failed with error: %+v, expected success.", curr, err)
			}
		})
	}
}

func TestQuietFail(t *testing.T) {
	testDir := buildDataContent(t)
	tests := []string{
		"grep -R datax " + testDir,
		"rm -R /root/data",
	}

	for _, curr := range tests {
		t.Run(curr, func(t *testing.T) {
			tokens := strings.Split(curr, " ")
			if err := Quiet(context.Background(), tokens[0], tokens[1:]...); err == nil {
				t.Errorf("run.Quiet(%s) command succeed, expected failure.", curr)
			}
		})
	}
}

func TestOutputSuccess(t *testing.T) {
	testDir := buildDataContent(t)
	tests := []struct {
		cmd    string
		output string
	}{
		{"grep -R data " + testDir, path.Join(testDir, "data") + ":random data\n"},
		{"echo foobar", "foobar\n"},
		{"echo -n foobar", "foobar"},
		{"cat " + path.Join(testDir, "data"), "random data"},
	}

	for _, curr := range tests {
		t.Run(curr.cmd, func(t *testing.T) {
			tokens := strings.Split(curr.cmd, " ")
			res := WithOutput(context.Background(), tokens[0], tokens[1:]...)
			if res.ExitCode != 0 {
				t.Errorf("run.WithOutput(%s) failed with exitCode: %b, expected success.", curr, res.ExitCode)
			}
			if res.StdOut != curr.output {
				t.Errorf("run.WithOutput(%s) failed with stdout: %s, expected empty stdout.", curr.cmd, res.StdOut)
			}
		})
	}
}

func TestOutputFail(t *testing.T) {
	testDir := buildDataContent(t)
	tests := []string{
		"grep -R foobar " + testDir,
		"cat /root/foobar",
	}

	for _, curr := range tests {
		t.Run(curr, func(t *testing.T) {
			tokens := strings.Split(curr, " ")
			res := WithOutput(context.Background(), tokens[0], tokens[1:]...)
			if res.ExitCode == 0 {
				t.Errorf("run.WithOutput(%s) command succeeded, expected failure.", curr)
			}
		})
	}
}

func TestCombinedOutputSuccess(t *testing.T) {
	testDir := buildDataContent(t)
	tests := []struct {
		cmd    string
		output string
	}{
		{"grep -R data " + testDir, path.Join(testDir, "data") + ":random data\n"},
		{"echo foobar", "foobar\n"},
		{"echo -n foobar", "foobar"},
		{"cat " + path.Join(testDir, "data"), "random data"},
	}

	for _, curr := range tests {
		t.Run(curr.cmd, func(t *testing.T) {
			tokens := strings.Split(curr.cmd, " ")
			res := WithCombinedOutput(context.Background(), tokens[0], tokens[1:]...)
			if res.ExitCode != 0 {
				t.Errorf("run.WithCombinedOutput(%s) failed with exitCode: %b, expected success.", curr, res.ExitCode)
			}
			if res.Combined != curr.output {
				t.Errorf("run.WithCombinedOutput(%s) failed with stdout: %s, expected empty stdout.", curr.cmd, res.StdOut)
			}
		})
	}
}

func TestCombinedOutputFail(t *testing.T) {
	testDir := buildDataContent(t)
	tests := []string{
		"grep -R foobar " + testDir,
		"cat /root/foobar",
	}

	for _, curr := range tests {
		t.Run(curr, func(t *testing.T) {
			tokens := strings.Split(curr, " ")
			res := WithCombinedOutput(context.Background(), tokens[0], tokens[1:]...)
			if res.ExitCode == 0 {
				t.Errorf("run.WithCombinedoutput(%s) command succeeded, expected failure.", curr)
			}
		})
	}
}

func TestOutputTimeoutSuccess(t *testing.T) {
	testDir := buildDataContent(t)
	tests := []struct {
		cmd    string
		output string
	}{
		{"grep -R data " + testDir, path.Join(testDir, "data") + ":random data\n"},
		{"echo foobar", "foobar\n"},
		{"echo -n foobar", "foobar"},
		{"cat " + path.Join(testDir, "data"), "random data"},
	}

	for _, curr := range tests {
		t.Run(curr.cmd, func(t *testing.T) {
			tokens := strings.Split(curr.cmd, " ")
			res := WithOutputTimeout(context.Background(), 1*time.Second, tokens[0], tokens[1:]...)
			if res.ExitCode != 0 {
				t.Errorf("run.WithOutputTimeout(%s) command failed with exitcode: %d, expected 0.", curr, res.ExitCode)
			}
			if res.StdOut != curr.output {
				t.Errorf("run.WithOutputTimeout(%s) command failed with stdout: %s, expected empty stdout.", curr.cmd, res.StdOut)
			}
		})
	}
}

func TestOutputTimeoutFail(t *testing.T) {
	testDir := buildDataContent(t)
	tests := []string{
		"grep -R foobar " + testDir,
		"cat /root/foobar",
	}

	for _, curr := range tests {
		t.Run(curr, func(t *testing.T) {
			tokens := strings.Split(curr, " ")
			res := WithOutputTimeout(context.Background(), 1*time.Second, tokens[0], tokens[1:]...)
			if res.ExitCode == 0 {
				t.Errorf("run.WithOutputTimeout(%s) command succeeded, expected failure.", curr)
			}
		})
	}
}

func TestCommandSpecSuccess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Skipping test: requires Linux")
	}

	type commandData struct {
		Data string
	}

	tests := []struct {
		spec CommandSpec
		data commandData
	}{
		{
			CommandSpec{"echo {{.Data}}", "failed to echo {{.Data}}"},
			commandData{"foobar"},
		},
		{
			CommandSpec{"cat {{.Data}}", "failed to cat file {{.Data}}"},
			commandData{"/proc/cpuinfo"},
		},
		{
			CommandSpec{"echo 'foobar' {{.Data}}", "failed to write to file {{.Data}}"},
			commandData{path.Join(t.TempDir(), "file.data")},
		},
	}

	for i, curr := range tests {
		t.Run(fmt.Sprintf("test-%d", i), func(t *testing.T) {
			if err := curr.spec.RunQuiet(context.Background(), curr.data); err != nil {
				t.Errorf("RunQuiet(%+v) = %+v, want: nil", curr.data, err)
			}
		})
	}
}

func TestCommandSpecFailure(t *testing.T) {
	type commandData struct {
		Data string
	}

	tests := []struct {
		spec          CommandSpec
		data          any
		internalError error
	}{
		{
			spec:          CommandSpec{"", "failed to echo {{.Data}}"},
			data:          commandData{"foobar"},
			internalError: ErrCommandTemplate,
		},
		{
			spec:          CommandSpec{"invalid field {{.UnknownField}}", "failed to echo {{.Data}}"},
			data:          commandData{"foobar"},
			internalError: ErrCommandTemplate,
		},
		{
			spec:          CommandSpec{"echo {{.Data}}", "invalid data {{.UnknownField}}"},
			data:          commandData{"foobar"},
			internalError: ErrTemplateError,
		},
		{
			spec: CommandSpec{"echoxx {{.Data}}", "invalid data {{.Data}}"},
			data: commandData{"foobar"},
		},
		{
			spec:          CommandSpec{"echo {{.Data", "failed to echo {{.Data}}"},
			data:          commandData{"foobar"},
			internalError: ErrCommandTemplate,
		},
		{
			spec:          CommandSpec{"{{.Data}} arg", "failed to run"},
			data:          commandData{""},
			internalError: ErrCommandTemplate,
		},
		{
			spec:          CommandSpec{"echo {{.Missing}}", "failed to run"},
			data:          map[string]string{},
			internalError: ErrCommandTemplate,
		},
	}

	for i, curr := range tests {
		t.Run(fmt.Sprintf("test-%d", i), func(t *testing.T) {
			err := curr.spec.RunQuiet(context.Background(), curr.data)
			if curr.internalError != nil && err != curr.internalError {
				t.Errorf("RunQuiet(%+v) = %+v, want: %+v", curr.data, err, curr.internalError)
			} else if err == nil {
				t.Errorf("RunQuiet(%+v) = %+v, want: non-nil", curr.data, err)
			}
		})
	}
}

func TestCommandFormat(t *testing.T) {
	type commandData struct {
		Data string
	}

	tests := []struct {
		name string
		cmd  string
		data commandData
		want []string
	}{
		{
			name: "preserves_spaces_in_interpolated_value",
			cmd:  "ip link delete {{.Data}}",
			data: commandData{"eth0 dev --extra"},
			want: []string{"ip", "link", "delete", "eth0 dev --extra"},
		},
		{
			name: "spaces_inside_template_action",
			cmd:  "echo {{ .Data }}",
			data: commandData{"a b"},
			want: []string{"echo", "a b"},
		},
		{
			name: "prefix_and_braces_in_action",
			cmd:  `echo key={{printf "a}}b"}} val={{.Data}}`,
			data: commandData{"x y"},
			want: []string{"echo", "key=a}}b", "val=x y"},
		},
		{
			name: "rune_literals_and_comments",
			cmd:  `echo {{/* " */}} {{printf "%c" '"'}} arg {{printf "%c" '"'}}`,
			data: commandData{},
			want: []string{"echo", `"`, "arg", `"`},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := (CommandSpec{Command: tc.cmd}).commandFormat(tc.data)
			if err != nil {
				t.Fatalf("commandFormat(%q) = %v, want nil", tc.cmd, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("commandFormat(%q) = %#v, want %#v", tc.cmd, got, tc.want)
			}
		})
	}
}
