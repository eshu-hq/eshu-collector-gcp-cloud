// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpcloud

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
)

func parseImageReferences(assetName, assetType string, data caiResourceDataWire, rawData json.RawMessage) []ImageReferenceObservation {
	sourceKind, ok := imageSourceKind(assetType)
	if !ok {
		return nil
	}
	owner := strings.TrimSpace(assetName)
	workload := workloadNameFromFullName(owner)
	seen := map[string]struct{}{}
	var out []ImageReferenceObservation
	add := func(image, container string) {
		image = strings.TrimSpace(strings.Trim(image, "\"'"))
		if !looksLikeImageReference(image) {
			return
		}
		key := image + "\x00" + strings.TrimSpace(container)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, ImageReferenceObservation{
			OwningFullResourceName: owner,
			ImageReference:         image,
			ImageDigest:            imageDigestFromReference(image),
			ContainerName:          strings.TrimSpace(container),
			SourceKind:             sourceKind,
			WorkloadName:           workload,
		})
	}
	containers := make([]caiContainerWire, 0, len(data.Template.Containers)+len(data.Template.Template.Containers))
	containers = append(containers, data.Template.Containers...)
	containers = append(containers, data.Template.Template.Containers...)
	for _, container := range containers {
		add(container.Image, container.Name)
	}
	if len(rawData) > 0 {
		var decoded any
		if json.Unmarshal(rawData, &decoded) == nil {
			collectImageRefs(decoded, add, 0)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ImageReference != out[j].ImageReference {
			return out[i].ImageReference < out[j].ImageReference
		}
		return out[i].ContainerName < out[j].ContainerName
	})
	return out
}

// collectImageRefs walks bounded decoded JSON collecting image strings under
// image-shaped keys and images named in a gce-container-declaration. It never
// retains surrounding metadata, env, or script text.
func collectImageRefs(value any, add func(image, container string), depth int) {
	if depth > 12 {
		return
	}
	switch typed := value.(type) {
	case map[string]any:
		containerName, _ := typed["name"].(string)
		keys := make([]string, 0, len(typed))
		for k := range typed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			child := typed[k]
			lower := strings.ToLower(k)
			if text, ok := child.(string); ok {
				switch lower {
				case "image", "dockerimage", "containerimage", "imagetype":
					add(text, containerName)
				case "value":
					// GCE metadata item: only a sibling key naming a container
					// declaration or image may contribute, and only image:
					// lines are read from the declaration text.
					if keyText, _ := typed["key"].(string); strings.EqualFold(strings.TrimSpace(keyText), "gce-container-declaration") {
						for _, line := range strings.Split(text, "\n") {
							line = strings.TrimSpace(line)
							if rest, ok := strings.CutPrefix(line, "image:"); ok {
								add(strings.TrimSpace(rest), "")
							}
							if rest, ok := strings.CutPrefix(line, "- image:"); ok {
								add(strings.TrimSpace(rest), "")
							}
						}
					} else if keyText, _ := typed["key"].(string); isImageMetadataKey(keyText) {
						add(text, "")
					}
				}
				continue
			}
			collectImageRefs(child, add, depth+1)
		}
	case []any:
		for _, child := range typed {
			collectImageRefs(child, add, depth+1)
		}
	}
}

func isImageMetadataKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "container-image", "gce-container-image", "image", "docker-image":
		return true
	default:
		return false
	}
}

func imageSourceKind(assetType string) (string, bool) {
	switch strings.TrimSpace(assetType) {
	case catalog.AssetTypeRunService, catalog.AssetTypeRunJob:
		return "cloud_run", true
	case catalog.AssetTypeGKECluster,
		// Real CAI Kubernetes workload asset types: container and
		// initContainer image specs live under spec.template.spec.
		"k8s.io/Pod", "apps.k8s.io/Deployment", "apps.k8s.io/StatefulSet",
		"apps.k8s.io/DaemonSet", "batch.k8s.io/Job", "batch.k8s.io/CronJob":
		return "gke", true
	case catalog.AssetTypeComputeInstance:
		return "gce", true
	case catalog.AssetTypeCloudFunctionsFunction:
		return "cloud_functions", true
	default:
		return "", false
	}
}

func workloadNameFromFullName(fullName string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(fullName), "/")
	if trimmed == "" {
		return ""
	}
	parts := strings.Split(trimmed, "/")
	name := strings.TrimSpace(parts[len(parts)-1])
	if name == "" || IsSensitiveText(name) {
		return ""
	}
	return name
}
