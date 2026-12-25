package meter

import (
	"maps"
	"testing"

	"github.com/evcc-io/evcc/util/templates"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
)

// TestKostalPlenticoreGridChargePower covers optional grid charging power on the
// Kostal Plenticore battery template: the register 1034 setpoint and the rendered
// meter field used by the optimizer as the grid-charge limit.
func TestKostalPlenticoreGridChargePower(t *testing.T) {
	tmpl, err := templates.ByName(templates.Meter, "kostal-plenticore-gen2")
	require.NoError(t, err)

	render := func(extra map[string]any) map[string]any {
		t.Helper()

		values := map[string]any{
			"usage":             "battery",
			"host":              "localhost",
			"port":              1502,
			"id":                71,
			"maxchargepower":    8000,
			"maxdischargepower": 8000,
			"capacity":          10,
		}
		maps.Copy(values, extra)

		b, _, err := tmpl.RenderResult(templates.Meter, templates.RenderModeInstance, values)
		require.NoError(t, err, string(b))

		var res map[string]any
		require.NoError(t, yaml.Unmarshal(b, &res), string(b))
		return res
	}

	chargeSetpoint := func(res map[string]any) any {
		t.Helper()

		mode := res["batterymode"].(map[string]any)
		sw := mode["set"].(map[string]any)["switch"].([]any)
		for _, c := range sw {
			cs := c.(map[string]any)
			if cs["case"] == 3 {
				return cs["set"].(map[string]any)["value"]
			}
		}
		t.Fatal("charge case missing")
		return nil
	}

	res := render(nil)
	require.EqualValues(t, -8000, chargeSetpoint(res))
	require.EqualValues(t, 8000, res["maxchargepower"])
	require.NotContains(t, res, "gridchargepower")

	res = render(map[string]any{"gridchargepower": 4200})
	require.EqualValues(t, -4200, chargeSetpoint(res), "grid charging uses gridchargepower")
	require.EqualValues(t, 8000, res["maxchargepower"], "PV charging keeps the overall charge limit")
	require.EqualValues(t, 4200, res["gridchargepower"])

	res = render(map[string]any{"gridchargepower": 9000})
	require.EqualValues(t, -8000, chargeSetpoint(res), "grid charge power is capped at maxchargepower")
	require.EqualValues(t, 8000, res["maxchargepower"])
	require.EqualValues(t, 8000, res["gridchargepower"])
}
