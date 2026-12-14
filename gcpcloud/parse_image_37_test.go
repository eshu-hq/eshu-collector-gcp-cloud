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
	 {"name":"//container.googleapis.com/projects/p/locations/us/clusters/c1","assetType":"container.googleapis.com/Cluster","resource":{"data":{"nodePools":[{"name":"pool","config":{"imageType":"COS_CONTAINERD"}}],"env":[{"name":"PASSWORD","value":"CANARY_SECRET_37"}]}}},
	 {"name":"//k8s.io/projects/p/locations/us/clusters/c1/namespaces/prod/apps/deployments/web","assetType":"apps.k8s.io/Deployment","resource":{"data":{"spec":{"template":{"spec":{"initContainers":[{"name":"migrate","image":"us.gcr.io/p/migrate:v9"}],"containers":[{"name":"web","image":"us.gcr.io/p/web:v2"},{"name":"proxy","image":"us.gcr.io/p/proxy@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}}}}}},
	 {"name":"//k8s.io/projects/p/locations/us/clusters/c1/namespaces/prod/batch/cronjobs/nightly","assetType":"batch.k8s.io/CronJob","resource":{"data":{"spec":{"jobTemplate":{"spec":{"template":{"spec":{"containers":[{"name":"job","image":"us.gcr.io/p/nightly:v1"}]}}}}}}}},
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
	if kinds["cloud_run"][0].WorkloadName != "api" || kinds["gke"][0].WorkloadName != "web" || kinds["gce"][0].WorkloadName != "vm1" || kinds["cloud_functions"][0].WorkloadName != "fn1" {
		t.Fatalf("workload names = %#v", kinds)
	}
	// Real GKE workloads: Deployment containers + initContainers and the
	// CronJob job-template container, with container names preserved.
	gkeRefs := map[string]string{}
	for _, img := range kinds["gke"] {
		gkeRefs[img.ContainerName] = img.ImageReference
	}
	for container, want := range map[string]string{
		"web":     "us.gcr.io/p/web:v2",
		"migrate": "us.gcr.io/p/migrate:v9",
		"job":     "us.gcr.io/p/nightly:v1",
	} {
		if gkeRefs[container] != want {
			t.Fatalf("gke container %q = %q, want %q (all: %#v)", container, gkeRefs[container], want, gkeRefs)
		}
	}
	if !strings.HasPrefix(gkeRefs["proxy"], "us.gcr.io/p/proxy@sha256:") {
		t.Fatalf("gke proxy digest ref = %q", gkeRefs["proxy"])
	}
	for _, assetType := range []string{"k8s.io/Pod", "apps.k8s.io/StatefulSet", "apps.k8s.io/DaemonSet", "batch.k8s.io/Job"} {
		if kind, ok := imageSourceKind(assetType); !ok || kind != "gke" {
			t.Fatalf("imageSourceKind(%q) = %q,%v want gke", assetType, kind, ok)
		}
	}
	// Envelope carries source_kind/workload_name.
	env, err := NewImageReferenceEnvelope(ImageReferenceObservation{
		Boundary: testGenerationBoundary(), OwningFullResourceName: kinds["gke"][0].OwningFullResourceName,
		ImageReference: kinds["gke"][0].ImageReference, SourceKind: "gke", WorkloadName: "web",
	}, testRedactionKey(t))
	if err != nil {
		t.Fatalf("envelope: %v", err)
	}
	if env.Payload["source_kind"] != "gke" || env.Payload["workload_name"] != "web" {
		t.Fatalf("payload = %#v", env.Payload)
	}
}
