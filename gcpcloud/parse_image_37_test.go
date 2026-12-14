// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpcloud

import (
	"strings"
	"testing"
)

func TestParseImageReferencesBroadenedRuntimesAndCanary(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"readTime":"2026-06-16T12:00:00Z","assets":[
	 {"name":"//run.googleapis.com/projects/p/locations/us/services/api","assetType":"run.googleapis.com/Service","resource":{"data":{"template":{"containers":[{"name":"main","image":"us.gcr.io/p/api:v1"}]}}}},
	 {"name":"//container.googleapis.com/projects/p/locations/us/clusters/c1","assetType":"container.googleapis.com/Cluster","resource":{"data":{"nodePools":[{"name":"pool","config":{"imageType":"gcr.io/p/node:v1"}}],"env":[{"name":"PASSWORD","value":"CANARY_SECRET_37"}]}}},
	 {"name":"//compute.googleapis.com/projects/p/zones/us-a/instances/vm1","assetType":"compute.googleapis.com/Instance","resource":{"data":{"metadata":{"items":[{"key":"gce-container-declaration","value":"spec:\n containers:\n - image: gcr.io/p/vm:v2\n env: TOKEN=CANARY_SECRET_37"}]}}}},
	 {"name":"//cloudfunctions.googleapis.com/projects/p/locations/us/functions/fn1","assetType":"cloudfunctions.googleapis.com/Function","resource":{"data":{"buildConfig":{"dockerImage":"gcr.io/p/fn:v3"}}}}
	]}`)
	page, err := ParseAssetsListPage(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	kinds := map[string][]ImageReferenceObservation{}
	var all strings.Builder
	for _, res := range page.Resources {
		for _, img := range res.ImageReferences {
			kinds[img.SourceKind] = append(kinds[img.SourceKind], img)
			all.WriteString(img.ImageReference + " " + img.WorkloadName + " " + img.ContainerName + "\n")
		}
	}
	if strings.Contains(all.String(), "CANARY_SECRET_37") {
		t.Fatalf("secret leaked via image refs: %s", all.String())
	}
	for _, want := range []string{"cloud_run", "gke", "gce", "cloud_functions"} {
		if len(kinds[want]) == 0 {
			t.Fatalf("missing image refs for %q, got %#v", want, kinds)
		}
	}
	if kinds["cloud_run"][0].WorkloadName != "api" || kinds["gke"][0].WorkloadName != "c1" || kinds["gce"][0].WorkloadName != "vm1" || kinds["cloud_functions"][0].WorkloadName != "fn1" {
		t.Fatalf("workload names = %#v", kinds)
	}
	// Envelope carries source_kind/workload_name.
	env, err := NewImageReferenceEnvelope(ImageReferenceObservation{
		Boundary: testGenerationBoundary(), OwningFullResourceName: kinds["gke"][0].OwningFullResourceName,
		ImageReference: kinds["gke"][0].ImageReference, SourceKind: "gke", WorkloadName: "c1",
	}, testRedactionKey(t))
	if err != nil {
		t.Fatalf("envelope: %v", err)
	}
	if env.Payload["source_kind"] != "gke" || env.Payload["workload_name"] != "c1" {
		t.Fatalf("payload = %#v", env.Payload)
	}
}
