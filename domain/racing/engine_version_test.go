package racing

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"testing"
)

// This digest was captured from the merged P2 implementation before version
// dispatch was introduced. It protects persisted version-1 inputs from drift.
func TestEngineVersionOneFrozenResult(t *testing.T) {
	// P2 floating-point results already differed in their last digits between
	// arm64 and amd64. Both hashes were captured from the merged P2 version.
	var want string
	switch runtime.GOARCH {
	case "arm64":
		want = "eafe80a3f55c64d896172f3bca0212a5b90bf7edc0bbe264c3b145bb73fa7820"
	case "amd64":
		want = "8fa05915b281ad3db920aa34a701f7bf1c9dc5e273cd334fa79d200be892b198"
	default:
		t.Skipf("no merged-P2 reference for %s", runtime.GOARCH)
	}
	input := engineFixture(t)
	result, err := RunRace(input)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
		t.Fatalf("version-1 race changed: SHA-256 %s; expected %s", got, want)
	}
}

func TestEngineVersionsReplayAndIsolation(t *testing.T) {
	base := engineFixture(t)
	inputs := []EngineInput{base, base}
	inputs[1].ConfigVersion = EngineConfigVersion2
	results := make([]EngineResult, len(inputs))
	for i, input := range inputs {
		var err error
		results[i], err = RunRace(input)
		if err != nil {
			t.Fatal(err)
		}
		if results[i].ConfigVersion != input.ConfigVersion {
			t.Fatalf("result config %q does not match input %q", results[i].ConfigVersion, input.ConfigVersion)
		}
	}
	// The frozen race exposes an actual effect from the revised coefficients.
	// Remove only the version label before comparing the calculated result.
	v1, v2 := results[0], results[1]
	v1.ConfigVersion = ""
	v2.ConfigVersion = ""
	if reflect.DeepEqual(v1, v2) {
		t.Fatal("version 2 produced no change to the calculated race")
	}
	// Run both versions repeatedly and concurrently. Each result must match its
	// own frozen serial result, regardless of the other input's configuration.
	var wg sync.WaitGroup
	errors := make(chan string, 40)
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			index := i % len(inputs)
			result, err := RunRace(inputs[index])
			if err != nil || !reflect.DeepEqual(result, results[index]) {
				errors <- fmt.Sprintf("version %s produced a different result: %v", inputs[index].ConfigVersion, err)
			}
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
	for _, version := range []string{"", "0", "3", "unknown"} {
		invalid := base
		invalid.ConfigVersion = version
		if _, err := RunRace(invalid); err == nil {
			t.Errorf("accepted unknown config version %q", version)
		}
	}
	invalid := base
	invalid.EngineVersion = "2"
	if _, err := RunRace(invalid); err == nil {
		t.Error("accepted unknown engine version")
	}
}
