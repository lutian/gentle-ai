package trust

import (
	"strings"
	"testing"
)

const scenarioDeps = "environment:\n  dependencies:\n    - name: payments\n      port: TRUST_PAY_PORT\n      recordings: stubs/payments\n    - name: bff\n      port: TRUST_BFF_PORT\n      openapi: contracts/bff.yaml\n"

func TestParseConfigAcceptsDriverScenariosOfRecordedStubs(t *testing.T) {
	cfg, err := ParseConfig([]byte("version: 1\nenabled: true\n" + scenarioDeps + "drivers:\n  - name: refused\n    kind: command\n    run: [true]\n    scenarios: {payments: refused}\n"))
	if err != nil {
		t.Fatalf("ParseConfig error = %v", err)
	}
	if got := cfg.Drivers[0].Scenarios["payments"]; got != "refused" {
		t.Fatalf("scenario = %q", got)
	}
}

func TestParseConfigRejectsScenariosItCannotSelect(t *testing.T) {
	for scenarios, want := range map[string]string{
		"{unknown: a}":    "drivers: refused selects a scenario of unknown, which is not in environment.dependencies",
		"{bff: a}":        "drivers: refused selects a scenario of bff, which has no recordings; an OpenAPI stub picks its response per request with the Prefer header, such as Prefer: code=404",
		"{payments: Bad}": "drivers: refused scenario \"Bad\" of payments must be lowercase letters, digits and dashes",
	} {
		_, err := ParseConfig([]byte("version: 1\nenabled: true\n" + scenarioDeps + "drivers:\n  - name: refused\n    kind: command\n    run: [true]\n    scenarios: " + scenarios + "\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("scenarios %s: err = %v, want %q", scenarios, err, want)
		}
	}
}

func TestCheckStubContractsChecksScenarioRecordingsAndSkipsFaults(t *testing.T) {
	root := stubProject(t, map[string]string{
		"../scenarios/refused/mappings/refused.json": `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 200, "jsonBody": {"status": "lost"}}}`,
		"../scenarios/down/mappings/reset.json":      `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"fault": "CONNECTION_RESET_BY_PEER"}}`,
		"../scenarios/slow/mappings/slow.json":       `{"request": {"method": "GET", "url": "/pay/1"}, "response": {"status": 200, "fixedDelayMilliseconds": 5000, "jsonBody": {"status": "paid"}}}`,
	})

	violations, err := CheckStubContracts(root, stubConfig())

	if err != nil || len(violations) != 1 || violations[0].Path != "stubs/pay/scenarios/refused/mappings/refused.json" || !strings.Contains(violations[0].Message, "at /status:") {
		t.Fatalf("violations = %#v, err = %v", violations, err)
	}
}
