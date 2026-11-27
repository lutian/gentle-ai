package trust

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeAndroid struct {
	emulatorExits bool
	blockMaestro  bool
	blockPull     bool
	cancelledAt   []string
	devices       string
	maestroErr    error
	calls         []string
	started       []string
	stopped       int
}

func (f *fakeAndroid) Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	call := filepath.Base(name) + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if (f.blockMaestro && strings.HasPrefix(call, "maestro")) || (f.blockPull && strings.Contains(call, " pull ")) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if ctx.Err() != nil {
		f.cancelledAt = append(f.cancelledAt, call)
		return nil, ctx.Err()
	}
	switch {
	case strings.HasPrefix(call, "adb devices"):
		return []byte("List of devices attached\n" + f.devices), nil
	case strings.Contains(call, "getprop sys.boot_completed"):
		if f.emulatorExits {
			return nil, errors.New("no devices/emulators found")
		}
		f.devices = "emulator-5554\tdevice\n"
		return []byte("1\n"), nil
	case strings.HasPrefix(call, "adb") && strings.Contains(call, " pull "):
		return nil, os.WriteFile(args[len(args)-1], []byte("mp4"), 0o644)
	case strings.Contains(call, "screencap"):
		return []byte("png"), nil
	case strings.HasPrefix(call, "maestro") && strings.Contains(call, " test "):
		for i, arg := range args {
			if arg == "--output" {
				_ = os.WriteFile(args[i+1], []byte("<testsuites/>"), 0o644)
			}
		}
		if !strings.Contains(strings.Join(env, " "), "MAESTRO_CLI_NO_ANALYTICS=1") {
			return nil, errors.New("analytics not disabled")
		}
		return []byte("maestro output\n"), f.maestroErr
	}
	return []byte("ok\n"), nil
}

func (f *fakeAndroid) Start(_ context.Context, _ string, _ []string, name string, args ...string) (func() error, <-chan struct{}, error) {
	f.started = append(f.started, filepath.Base(name)+" "+strings.Join(args, " "))
	f.calls = append(f.calls, "start "+filepath.Base(name)+" "+strings.Join(args, " "))
	done := make(chan struct{})
	if f.emulatorExits && filepath.Base(name) == "emulator" {
		close(done)
	}
	return func() error { f.stopped++; return nil }, done, nil
}

func useFakeAndroid(t *testing.T, f *fakeAndroid) {
	t.Helper()
	previous, previousPoll, previousCleanup := androidTools, androidBootPoll, androidCleanupTimeout
	androidTools, androidBootPoll = f, time.Millisecond
	t.Cleanup(func() { androidTools, androidBootPoll, androidCleanupTimeout = previous, previousPoll, previousCleanup })
}

func androidProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, rel := range []string{"android/gradlew", "android/.maestro/answer-no.yaml", "android/app/build/outputs/apk/debug/app-debug.apk"} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func androidSpec() DriverSpec {
	return DriverSpec{Name: "answer-no", Kind: DriverAndroid, App: "android", Flow: "android/.maestro/answer-no.yaml"}
}

func indexOf(calls []string, prefix string) int {
	for i, call := range calls {
		if strings.HasPrefix(call, prefix) {
			return i
		}
	}
	return -1
}

func TestAndroidDriverBuildsInstallsRecordsAndRunsTheFlow(t *testing.T) {
	root := androidProject(t)
	fake := &fakeAndroid{devices: "emulator-5554\tdevice\n"}
	useFakeAndroid(t, fake)
	out := filepath.Join(root, "out")

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: out, Env: map[string]string{"TRUST_API_PORT": "18431"}, Spec: androidSpec()})

	if !result.Passed {
		t.Fatalf("result = %#v, want pass", result)
	}
	order := []string{"gradlew :app:assembleDebug", "adb -s emulator-5554 install -r " + filepath.Join(root, "android", "app", "build", "outputs", "apk", "debug", "app-debug.apk"), "maestro --device emulator-5554 test", "adb -s emulator-5554 shell pkill -INT screenrecord", "adb -s emulator-5554 pull /sdcard/gtrust-answer-no.mp4", "adb -s emulator-5554 exec-out screencap -p"}
	last := -1
	for _, step := range order {
		i := indexOf(fake.calls, step)
		if i <= last {
			t.Fatalf("calls = %q, want %q after the previous step", fake.calls, step)
		}
		last = i
	}
	maestro := fake.calls[indexOf(fake.calls, "maestro --device emulator-5554 test")]
	for _, want := range []string{filepath.Join(root, "android", ".maestro", "answer-no.yaml"), "-e TRUST_API_PORT=18431", "--format junit"} {
		if !strings.Contains(maestro, want) {
			t.Fatalf("maestro call = %q, want %q", maestro, want)
		}
	}
	if len(fake.started) != 1 || !strings.HasPrefix(fake.started[0], "adb -s emulator-5554 shell screenrecord") || fake.stopped != 1 {
		t.Fatalf("background = %q stopped %d, want one screenrecord started and stopped", fake.started, fake.stopped)
	}
	for _, name := range []string{"answer-no.log", "answer-no-junit.xml", "answer-no.mp4", "answer-no-final.png"} {
		if !containsArtifact(result.Artifacts, filepath.Join(out, name)) {
			t.Fatalf("artifacts = %q, want %s", result.Artifacts, name)
		}
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Fatalf("artifact %s: %v", name, err)
		}
	}
}

func containsArtifact(artifacts []string, want string) bool {
	for _, a := range artifacts {
		if a == want {
			return true
		}
	}
	return false
}

func TestAndroidDriverFailsWhenTheFlowFailsButKeepsTheRecording(t *testing.T) {
	root := androidProject(t)
	fake := &fakeAndroid{devices: "emulator-5554\tdevice\n", maestroErr: errors.New("exit status 1")}
	useFakeAndroid(t, fake)

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: androidSpec()})

	if result.Passed || !strings.Contains(result.Detail, "maestro") {
		t.Fatalf("result = %#v, want a maestro failure", result)
	}
	if !containsArtifact(result.Artifacts, filepath.Join(root, "out", "answer-no.mp4")) {
		t.Fatalf("artifacts = %q, want the recording of the failing flow", result.Artifacts)
	}
}

func TestAndroidDriverBootsTheConfiguredAVDAndShutsItDown(t *testing.T) {
	root := androidProject(t)
	fake := &fakeAndroid{}
	useFakeAndroid(t, fake)
	spec := androidSpec()
	spec.AVD = "gentle-trust-35"

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: spec})

	if !result.Passed {
		t.Fatalf("result = %#v, want pass", result)
	}
	if len(fake.started) != 2 || !strings.HasPrefix(fake.started[0], "emulator -avd gentle-trust-35 -no-window") {
		t.Fatalf("background = %q, want the emulator started first", fake.started)
	}
	if indexOf(fake.calls, "start emulator") < indexOf(fake.calls, "gradlew") {
		t.Fatalf("calls = %q, want the build before the emulator boots so they do not compete for CPU", fake.calls)
	}
	for _, step := range []string{"adb -s emulator-5554 shell settings put global hide_error_dialogs 1", "adb -s emulator-5554 shell settings put global window_animation_scale 0", "adb -s emulator-5554 shell am broadcast -a android.intent.action.CLOSE_SYSTEM_DIALOGS"} {
		if i := indexOf(fake.calls, step); i < 0 || i > indexOf(fake.calls, "adb -s emulator-5554 install") {
			t.Fatalf("calls = %q, want %q before install", fake.calls, step)
		}
	}
	if indexOf(fake.calls, "adb -s emulator-5554 emu kill") < indexOf(fake.calls, "adb -s emulator-5554 exec-out screencap") {
		t.Fatalf("calls = %q, want the emulator killed at the end", fake.calls)
	}
	if fake.stopped != 2 {
		t.Fatalf("stopped = %d, want recording and emulator stopped", fake.stopped)
	}
}

func TestAndroidDriverFailsWithoutADeviceOrAVD(t *testing.T) {
	root := androidProject(t)
	fake := &fakeAndroid{}
	useFakeAndroid(t, fake)

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: androidSpec()})

	if result.Passed || !strings.Contains(result.Detail, "no Android device connected and no avd configured") {
		t.Fatalf("result = %#v, want a missing device failure", result)
	}
	if indexOf(fake.calls, "gradlew") >= 0 {
		t.Fatalf("calls = %q, want no build without a device", fake.calls)
	}
}

func TestParseConfigValidatesAndroidDrivers(t *testing.T) {
	if _, err := ParseConfig([]byte("version: 1\nenabled: true\ndrivers:\n  - name: a\n    kind: android\n    app: android\n    flow: android/.maestro/a.yaml\n    avd: gentle-trust-35\n")); err != nil {
		t.Fatalf("ParseConfig error = %v", err)
	}
	for body, want := range map[string]string{
		"drivers:\n  - name: a\n    kind: android\n    flow: f.yaml\n":                "needs app",
		"drivers:\n  - name: a\n    kind: android\n    app: android\n":                "needs flow",
		"drivers:\n  - name: a\n    kind: android\n    app: ../x\n    flow: f.yaml\n": "project-relative",
		"drivers:\n  - name: a\n    kind: command\n    run: [x]\n    app: android\n":  "command drivers do not use app",
	} {
		if _, err := ParseConfig([]byte("version: 1\nenabled: true\n" + body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("ParseConfig(%q) error = %v, want %q", body, err, want)
		}
	}
}

func TestAndroidDriverStopsWaitingWhenTheEmulatorExits(t *testing.T) {
	root := androidProject(t)
	fake := &fakeAndroid{emulatorExits: true}
	useFakeAndroid(t, fake)
	spec := androidSpec()
	spec.AVD = "missing-avd"

	start := time.Now()
	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: spec})

	if result.Passed || !strings.Contains(result.Detail, "emulator missing-avd exited before it finished booting") {
		t.Fatalf("result = %#v, want an early exit failure", result)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("waited %s after the emulator exited", time.Since(start))
	}
}

func TestFindAPKSkipsDanglingMatches(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "app", "build", "outputs", "apk", "debug")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "app-debug.apk"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "gone.apk"), filepath.Join(out, "a-broken.apk")); err != nil {
		t.Fatal(err)
	}

	apk, err := findAPK(dir, "")

	if err != nil || apk != filepath.Join(out, "app-debug.apk") {
		t.Fatalf("findAPK = %q, %v; want the real APK", apk, err)
	}
}

func TestAndroidDriverKeepsArtifactsAndShutsDownWhenItTimesOut(t *testing.T) {
	root := androidProject(t)
	fake := &fakeAndroid{blockMaestro: true}
	useFakeAndroid(t, fake)
	spec := androidSpec()
	spec.AVD = "gentle-trust-35"
	spec.Timeout = "100ms"

	result := RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: spec})

	if result.Passed || !strings.HasPrefix(result.Detail, "timed out after 100ms") {
		t.Fatalf("result = %#v, want a timeout failure", result)
	}
	if len(fake.cancelledAt) > 0 {
		t.Fatalf("cleanup ran with a cancelled context: %q", fake.cancelledAt)
	}
	if !containsArtifact(result.Artifacts, filepath.Join(root, "out", "answer-no.mp4")) {
		t.Fatalf("artifacts = %q, want the recording of the timed out flow", result.Artifacts)
	}
	if indexOf(fake.calls, "adb -s emulator-5554 emu kill") < 0 {
		t.Fatalf("calls = %q, want the emulator shut down", fake.calls)
	}
}

func TestAndroidDriverShutsTheEmulatorDownEvenWhenCleanupHangs(t *testing.T) {
	root := androidProject(t)
	fake := &fakeAndroid{blockMaestro: true, blockPull: true}
	useFakeAndroid(t, fake)
	androidCleanupTimeout = 100 * time.Millisecond
	spec := androidSpec()
	spec.AVD = "gentle-trust-35"
	spec.Timeout = "100ms"

	RunDriver(context.Background(), RunRequest{Root: root, ArtifactDir: filepath.Join(root, "out"), Spec: spec})

	if indexOf(fake.calls, "adb -s emulator-5554 emu kill") < 0 {
		t.Fatalf("calls = %q, want the emulator shut down", fake.calls)
	}
	for _, call := range fake.cancelledAt {
		if strings.Contains(call, "emu kill") {
			t.Fatalf("emu kill ran with a cancelled context after a hung pull: %q", fake.cancelledAt)
		}
	}
}
