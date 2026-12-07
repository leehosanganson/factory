package restapi

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestWorkerClaimSchemaIncludesImplementedFields(t *testing.T) {
	data, err := os.ReadFile("../../docs/openapi/rest-api-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]any{
		"RemoteWorkerClaimRequest":  remoteClaimRequest{},
		"RemoteWorkerClaimResponse": remoteClaimResponse{},
		"HarnessSettings":           HarnessSettings{},
	} {
		t.Run(name, func(t *testing.T) {
			properties := document.Components.Schemas[name].Properties
			typeOf := reflect.TypeOf(value)
			for i := 0; i < typeOf.NumField(); i++ {
				field := strings.Split(typeOf.Field(i).Tag.Get("json"), ",")[0]
				if _, ok := properties[field]; !ok {
					t.Errorf("schema rejects implemented field %s", field)
				}
			}
		})
	}
}
