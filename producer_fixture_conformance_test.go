// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	collector "github.com/eshu-hq/eshu-collector-gcp-cloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/redact"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"golang.org/x/oauth2"
	"gopkg.in/yaml.v3"
)

const (
	producerFixturePath    = "testdata/conformance/producer-fixture.json"
	producerFixturePinPath = "testdata/conformance/producer-fixture.pin.json"
)

func TestProducerFixtureConformance(t *testing.T) {
	t.Parallel()

	var manifest conformance.Manifest
	if err := yaml.Unmarshal(collector.ManifestYAML, &manifest); err != nil {
		t.Fatalf("yaml.Unmarshal(manifest.yaml): %v", err)
	}
	contract := manifest.Contract()
	schemas := fixturepack.Schemas()

	declaredKinds := make([]string, 0, len(manifest.Spec.EmittedFacts))
	for _, family := range manifest.Spec.EmittedFacts {
		declaredKinds = append(declaredKinds, family.Kind)
	}
	sort.Strings(declaredKinds)

	// Start the local offline GCP stub server and HTTP client outside Collect()
	// so repeated Collect runs exercise the real LiveClient -> Source -> ToSDKResult
	// code path deterministically with zero external network or credential access.
	server := newConformanceGCPServer(t)
	defer server.Close()

	client := gcpruntime.LiveClient{
		CredentialRef:           "example-readonly-sa",
		TokenSource:             oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "redacted"}),
		HTTPClient:              server.Client(),
		Endpoint:                server.URL,
		ResourceManagerEndpoint: server.URL,
		MaxAttempts:             1,
	}

	key, err := redact.NewKey([]byte("eshu-gcp-conformance-fixture-key"))
	if err != nil {
		t.Fatalf("redact.NewKey: %v", err)
	}

	fixedObservedAt := time.Date(2026, time.June, 9, 12, 0, 0, 0, time.UTC)
	scopeCfg := gcpruntime.ScopeConfig{
		ParentScopeKind:      catalog.ParentScopeProject,
		ParentScopeID:        "example-project",
		AssetTypeFamily:      "mixed",
		ContentFamily:        "resource",
		LocationBucket:       "global",
		DirectTagsEnabled:    true,
		EffectiveTagsEnabled: true,
		CredentialRef:        "example-readonly-sa",
		FencingToken:         1,
	}
	runtimeCfg := gcpruntime.Config{
		CollectorInstanceID: "gcp-cloud-conformance",
		Scopes:              []gcpruntime.ScopeConfig{scopeCfg},
	}
	resolvedScopes := runtimeCfg.ResolvedScopes()
	if len(resolvedScopes) != 1 {
		t.Fatalf("resolved scopes = %d, want 1", len(resolvedScopes))
	}

	// gcpruntime.Source.NextClaimed and ToSDKResult enforce a positive int64
	// fencing token so stale scans fail closed.
	claim := sdk.Claim{
		ComponentID:   collector.ComponentID,
		InstanceID:    runtimeCfg.CollectorInstanceID,
		CollectorKind: collector.CollectorKind,
		SourceSystem:  collector.SourceSystem,
		Scope:         sdk.Scope{ID: resolvedScopes[0].ScopeID, Kind: "account"},
		SourceRunID:   "gen-conformance-1",
		GenerationID:  "gen-conformance-1",
		WorkItemID:    "work-conformance-1",
		FencingToken:  "1",
		Attempt:       1,
		Deadline:      fixedObservedAt.Add(time.Hour),
		ConfigHandle:  "component-config:gcp-cloud-conformance",
	}

	collect := func() (sdk.Result, error) {
		source := &gcpruntime.Source{
			Config:       runtimeCfg,
			Provider:     client,
			TagProvider:  client,
			RedactionKey: key,
			Clock:        func() time.Time { return fixedObservedAt },
		}
		snapshot, ok, err := source.NextClaimed(context.Background(), claim)
		if err != nil {
			return sdk.Result{}, err
		}
		if !ok {
			return sdk.Result{}, fmt.Errorf("NextClaimed returned ok=false")
		}
		return gcpruntime.ToSDKResult(claim, snapshot)
	}

	baseOpts := conformance.ProducerFixtureOptions{
		PayloadSchemas:          schemas,
		Contract:                &contract,
		HostRewrites:            map[string]string{server.URL: "https://gcp-api.example.test"},
		EnforcePlaceholderHosts: true,
	}

	if os.Getenv("UPDATE_PRODUCER_FIXTURE") == "1" {
		recorded, err := conformance.VerifyProducerFixture(conformance.VerifyProducerFixtureOptions{
			ProducerFixtureOptions: baseOpts,
			Collect:                collect,
		})
		if err != nil {
			t.Fatalf("VerifyProducerFixture (update): %v", err)
		}
		writeProducerFixtureArtifacts(t, recorded)
	}

	committedJSON, err := os.ReadFile(producerFixturePath)
	if err != nil {
		t.Fatalf("os.ReadFile(%s): %v", producerFixturePath, err)
	}
	committedPinRaw, err := os.ReadFile(producerFixturePinPath)
	if err != nil {
		t.Fatalf("os.ReadFile(%s): %v", producerFixturePinPath, err)
	}
	var committedPin conformance.ProducerFixturePin
	if err := json.Unmarshal(committedPinRaw, &committedPin); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", producerFixturePinPath, err)
	}

	if committedPin.SchemaVersion != conformance.ProducerFixturePinSchemaVersion {
		t.Fatalf("pin schema_version = %q, want %q", committedPin.SchemaVersion, conformance.ProducerFixturePinSchemaVersion)
	}
	if committedPin.FixturePath != producerFixturePath {
		t.Fatalf("pin fixture_path = %q, want %q", committedPin.FixturePath, producerFixturePath)
	}

	artifact, err := conformance.VerifyProducerFixture(conformance.VerifyProducerFixtureOptions{
		ProducerFixtureOptions: baseOpts,
		Collect:                collect,
		CommittedJSON:          committedJSON,
		CommittedSHA256:        committedPin.SHA256,
	})
	if err != nil {
		t.Fatalf("VerifyProducerFixture: %v", err)
	}

	if committedPin.FactCount != artifact.FactCount {
		t.Fatalf("pin fact_count = %d, want %d", committedPin.FactCount, artifact.FactCount)
	}
	if !slices.Equal(committedPin.FactKinds, artifact.FactKinds) {
		t.Fatalf("pin fact_kinds = %v, want %v", committedPin.FactKinds, artifact.FactKinds)
	}
	if !slices.Equal(artifact.FactKinds, declaredKinds) {
		t.Fatalf("emitted fact kinds = %v, want manifest declared kinds %v", artifact.FactKinds, declaredKinds)
	}

	canonicalText := string(artifact.CanonicalJSON)
	for _, forbidden := range []string{"EXAMPLE_STARTUP_SECRET", "alice@example.test", "127.0.0.1", "localhost"} {
		if strings.Contains(canonicalText, forbidden) {
			t.Fatalf("canonical producer fixture leaked forbidden string %q", forbidden)
		}
	}
	verifyCanonicalCloudDecodes(t, artifact.CanonicalJSON)
}

func verifyCanonicalCloudDecodes(t *testing.T, canonicalJSON []byte) {
	t.Helper()
	var result sdk.Result
	if err := json.Unmarshal(canonicalJSON, &result); err != nil {
		t.Fatalf("json.Unmarshal(canonical fixture): %v", err)
	}
	decodedCounts := map[string]int{}
	for _, fact := range result.Facts {
		env := factschema.Envelope{FactKind: fact.Kind, SchemaVersion: fact.SchemaVersion, Payload: fact.Payload}
		switch fact.Kind {
		case factschema.FactKindCloudResource:
			got, err := factschema.DecodeCloudResource(env)
			if err != nil || got.Provider != "gcp" {
				t.Fatalf("DecodeCloudResource(%s): provider=%q err=%v", fact.StableKey, got.Provider, err)
			}
		case factschema.FactKindCloudRelationship:
			got, err := factschema.DecodeCloudRelationship(env)
			if err != nil || got.Provider != "gcp" {
				t.Fatalf("DecodeCloudRelationship(%s): provider=%q err=%v", fact.StableKey, got.Provider, err)
			}
		case factschema.FactKindCloudDNSRecord:
			got, err := factschema.DecodeCloudDNSRecord(env)
			if err != nil || got.Provider != "gcp" {
				t.Fatalf("DecodeCloudDNSRecord(%s): provider=%q err=%v", fact.StableKey, got.Provider, err)
			}
		case factschema.FactKindCloudTagObservation:
			got, err := factschema.DecodeCloudTagObservation(env)
			if err != nil || got.Provider != "gcp" || len(got.TagValueFingerprints) == 0 {
				t.Fatalf("DecodeCloudTagObservation(%s): provider=%q fps=%d err=%v", fact.StableKey, got.Provider, len(got.TagValueFingerprints), err)
			}
		case factschema.FactKindCloudWarning:
			got, err := factschema.DecodeCloudWarning(env)
			if err != nil || got.Provider != "gcp" {
				t.Fatalf("DecodeCloudWarning(%s): provider=%q err=%v", fact.StableKey, got.Provider, err)
			}
		default:
			continue
		}
		decodedCounts[fact.Kind]++
	}
	for _, kind := range []string{
		factschema.FactKindCloudResource,
		factschema.FactKindCloudRelationship,
		factschema.FactKindCloudDNSRecord,
		factschema.FactKindCloudTagObservation,
		factschema.FactKindCloudWarning,
	} {
		if decodedCounts[kind] == 0 {
			t.Fatalf("producer fixture emitted 0 %q facts", kind)
		}
	}
}

func writeProducerFixtureArtifacts(t *testing.T, artifact conformance.ProducerFixtureArtifact) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(producerFixturePath), 0o755); err != nil {
		t.Fatalf("os.MkdirAll: %v", err)
	}
	if err := os.WriteFile(producerFixturePath, artifact.CanonicalJSON, 0o600); err != nil {
		t.Fatalf("os.WriteFile(%s): %v", producerFixturePath, err)
	}
	pinBytes, err := json.MarshalIndent(artifact.Pin(producerFixturePath), "", "  ")
	if err != nil {
		t.Fatalf("json.MarshalIndent(pin): %v", err)
	}
	pinBytes = append(pinBytes, '\n')
	if err := os.WriteFile(producerFixturePinPath, pinBytes, 0o600); err != nil {
		t.Fatalf("os.WriteFile(%s): %v", producerFixturePinPath, err)
	}
}

func newConformanceGCPServer(t *testing.T) *httptest.Server {
	t.Helper()
	const vmName = "//compute.googleapis.com/projects/example-project/zones/us-central1-a/instances/web-1"

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/projects/example-project/assets", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Authorization") != "Bearer redacted" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("pageToken") {
		case "":
			_, _ = w.Write([]byte(conformanceCAIPage1JSON))
		case "page-2":
			_, _ = w.Write([]byte(conformanceCAIPage2JSON))
		default:
			http.Error(w, "unknown pageToken", http.StatusBadRequest)
		}
	})
	mux.HandleFunc("/v3/tagBindings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("parent") == vmName {
			_, _ = w.Write([]byte(`{"tagBindings":[{"tagValue":"tagValues/1001","tagValueNamespacedName":"123456789/env/prod"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"tagBindings":[]}`))
	})
	mux.HandleFunc("/v3/effectiveTags", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"code":403,"message":"permission denied"}}`, http.StatusForbidden)
	})
	return httptest.NewServer(mux)
}

const conformanceCAIPage1JSON = `{
  "readTime": "2026-06-09T12:00:00Z",
  "nextPageToken": "page-2",
  "assets": [
    {
      "name": "//compute.googleapis.com/projects/example-project/zones/us-central1-a/instances/web-1",
      "assetType": "compute.googleapis.com/Instance",
      "updateTime": "2026-06-09T11:50:00Z",
      "ancestors": [
        "projects/123456789",
        "organizations/9988776655"
      ],
      "iamPolicy": {
        "etag": "etag-vm-1",
        "bindings": [
          {
            "role": "roles/compute.viewer",
            "members": [
              "serviceAccount:reader@example-project.iam.gserviceaccount.com",
              "user:alice@example.test"
            ]
          }
        ]
      },
      "relatedAsset": {
        "asset": "//storage.googleapis.com/projects/_/buckets/example-bucket",
        "assetType": "storage.googleapis.com/Bucket",
        "relationshipType": "USES"
      },
      "resource": {
        "location": "us-central1-a",
        "data": {
          "name": "web-1",
          "status": "RUNNING",
          "machineType": "zones/us-central1-a/machineTypes/e2-standard-2",
          "labels": {
            "env": "prod",
            "team": "platform"
          },
          "metadata": {
            "items": [
              {
                "key": "startup-script",
                "value": "#!/bin/sh\nexport DEMO=EXAMPLE_STARTUP_SECRET"
              }
            ]
          }
        }
      }
    },
    {
      "name": "//storage.googleapis.com/projects/_/buckets/example-bucket",
      "assetType": "storage.googleapis.com/Bucket",
      "updateTime": "2026-06-09T11:50:00Z",
      "ancestors": [
        "projects/123456789",
        "organizations/9988776655"
      ],
      "resource": {
        "location": "us-central1",
        "data": {
          "name": "example-bucket",
          "labels": {
            "tier": "archive"
          }
        }
      }
    },
    {
      "name": "//secretmanager.googleapis.com/projects/example-project/secrets/app-config",
      "assetType": "secretmanager.googleapis.com/Secret",
      "updateTime": "2026-06-09T11:50:00Z",
      "ancestors": [
        "projects/123456789",
        "organizations/9988776655"
      ],
      "iamPolicy": {
        "etag": "etag-secret-1",
        "bindings": [
          {
            "role": "roles/secretmanager.secretAccessor",
            "members": [
              "serviceAccount:reader@example-project.iam.gserviceaccount.com",
              "user:alice@example.test"
            ]
          }
        ]
      },
      "resource": {
        "location": "global",
        "data": {
          "name": "projects/123456789/secrets/app-config"
        }
      }
    }
  ]
}`

const conformanceCAIPage2JSON = `{
  "readTime": "2026-06-09T12:00:00Z",
  "assets": [
    {
      "name": "//dns.googleapis.com/projects/example-project/managedZones/example-zone/rrsets/api.example.test./A",
      "assetType": "dns.googleapis.com/ResourceRecordSet",
      "updateTime": "2026-06-09T11:50:00Z",
      "ancestors": [
        "projects/123456789",
        "organizations/9988776655"
      ],
      "resource": {
        "location": "global",
        "data": {
          "name": "api.example.test.",
          "type": "A",
          "ttl": 300,
          "rrdatas": [
            "203.0.113.10"
          ]
        }
      }
    },
    {
      "name": "//run.googleapis.com/projects/example-project/locations/us-central1/services/checkout",
      "assetType": "run.googleapis.com/Service",
      "updateTime": "2026-06-09T11:50:00Z",
      "ancestors": [
        "projects/123456789",
        "organizations/9988776655"
      ],
      "resource": {
        "location": "us-central1",
        "data": {
          "name": "checkout",
          "template": {
            "containers": [
              {
                "name": "app",
                "image": "us-central1-docker.pkg.dev/example-project/apps/checkout@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
              }
            ]
          }
        }
      }
    },
    {
      "name": "//iam.googleapis.com/projects/example-project/serviceAccounts/deployer@example-project.iam.gserviceaccount.com",
      "assetType": "iam.googleapis.com/ServiceAccount",
      "updateTime": "2026-06-09T11:50:00Z",
      "ancestors": [
        "projects/123456789",
        "organizations/9988776655"
      ],
      "iamPolicy": {
        "etag": "etag-sa-1",
        "bindings": [
          {
            "role": "roles/iam.workloadIdentityUser",
            "members": [
              "serviceAccount:example-project.svc.id.goog[prod/checkout]"
            ]
          }
        ]
      },
      "resource": {
        "location": "global",
        "data": {
          "displayName": "Deployer SA",
          "email": "deployer@example-project.iam.gserviceaccount.com"
        }
      }
    }
  ]
}`
