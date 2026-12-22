package kubernetes

import (
	"bytes"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promutil"
)

func TestParseEndpointsListFailure(t *testing.T) {
	f := func(s string) {
		t.Helper()
		r := bytes.NewBufferString(s)
		objectsByKey, _, err := parseEndpointsList(r)
		if err == nil {
			t.Fatalf("expecting non-nil error")
		}
		if len(objectsByKey) != 0 {
			t.Fatalf("unexpected non-empty objectsByKey: %v", objectsByKey)
		}
	}
	f(``)
	f(`[1,23]`)
	f(`{"items":[{"metadata":1}]}`)
	f(`{"items":[{"metadata":{"labels":[1]}}]}`)
}

func TestParseEndpointsListSuccess(t *testing.T) {
	data := `
{
  "kind": "EndpointsList",
  "apiVersion": "v1",
  "metadata": {
    "selfLink": "/api/v1/endpoints",
    "resourceVersion": "128055"
  },
  "items": [
    {
      "metadata": {
        "name": "kubernetes",
        "namespace": "default",
        "selfLink": "/api/v1/namespaces/default/endpoints/kubernetes",
        "uid": "0972c7d9-c267-4b93-a090-a417eeb9b385",
        "resourceVersion": "150",
        "creationTimestamp": "2020-03-16T20:44:25Z",
        "labels": {
          "foo": "bar"
        },
        "annotations": {
            "x": "y"
        }
      },
      "subsets": [
        {
          "addresses": [
            {
	      "hostname": "aaa.bbb",
	      "nodeName": "test-node",
              "ip": "172.17.0.2",
              "targetRef": {
                "kind": "Pod",
                "namespace": "kube-system",
                "name": "coredns-6955765f44-lnp6t",
                "uid": "cbddb2b6-5b85-40f1-8819-9a59385169bb",
                "resourceVersion": "124878"
              }
            }
          ],
          "ports": [
            {
              "name": "https",
              "port": 8443,
              "protocol": "TCP"
            }
          ]
        }
      ]
    }
  ]
}
`
	r := bytes.NewBufferString(data)
	objectsByKey, meta, err := parseEndpointsList(r)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	expectedResourceVersion := "128055"
	if meta.ResourceVersion != expectedResourceVersion {
		t.Fatalf("unexpected resource version; got %s; want %s", meta.ResourceVersion, expectedResourceVersion)
	}

	sortedLabelss := getSortedLabelss(objectsByKey)
	expectedLabelss := []*promutil.Labels{
		promutil.NewLabelsFromMap(map[string]string{
			"__address__": "172.17.0.2:8443",
			"__meta_kubernetes_endpoint_address_target_kind":  "Pod",
			"__meta_kubernetes_endpoint_address_target_name":  "coredns-6955765f44-lnp6t",
			"__meta_kubernetes_endpoint_hostname":             "aaa.bbb",
			"__meta_kubernetes_endpoint_node_name":            "test-node",
			"__meta_kubernetes_endpoint_port_name":            "https",
			"__meta_kubernetes_endpoint_port_protocol":        "TCP",
			"__meta_kubernetes_endpoint_ready":                "true",
			"__meta_kubernetes_endpoints_name":                "kubernetes",
			"__meta_kubernetes_endpoints_annotation_x":        "y",
			"__meta_kubernetes_endpoints_annotationpresent_x": "true",
			"__meta_kubernetes_endpoints_label_foo":           "bar",
			"__meta_kubernetes_endpoints_labelpresent_foo":    "true",
			"__meta_kubernetes_namespace":                     "default",
		}),
	}
	if !areEqualLabelss(sortedLabelss, expectedLabelss) {
		t.Fatalf("unexpected labels:\ngot\n%v\nwant\n%v", sortedLabelss, expectedLabelss)
	}
}

func TestGetEndpointsLabels(t *testing.T) {
	type testArgs struct {
		containerPorts     map[string][]ContainerPort
		initContainerPorts map[string][]ContainerPort
		endpointPorts      []EndpointPort
	}
	f := func(t *testing.T, args testArgs, wantLabels []*promutil.Labels) {
		t.Helper()
		eps := Endpoints{
			Metadata: ObjectMeta{
				Name:      "test-eps",
				Namespace: "default",
			},
			Subsets: []EndpointSubset{
				{
					Ports: args.endpointPorts,
					Addresses: []EndpointAddress{
						{
							IP: "10.13.15.15",
							TargetRef: ObjectReference{
								Kind:      "Pod",
								Namespace: "default",
								Name:      "test-pod",
							},
						},
					},
				},
			},
		}
		svc := Service{
			Metadata: ObjectMeta{
				Name:      "test-eps",
				Namespace: "default",
			},
			Spec: ServiceSpec{
				ClusterIP: "1.2.3.4",
				Type:      "service-type",
				Ports: []ServicePort{
					{
						Name: "test-port",
						Port: 8081,
					},
				},
			},
		}
		pod := Pod{
			Metadata: ObjectMeta{
				UID:       "pod-uid",
				Name:      "test-pod",
				Namespace: "default",
			},
			Spec: PodSpec{
				NodeName: "test-node",
			},
			Status: PodStatus{
				Phase:  "abc",
				PodIP:  "192.168.15.1",
				HostIP: "4.5.6.7",
			},
		}
		node := Node{
			Metadata: ObjectMeta{
				Labels: promutil.NewLabelsFromMap(map[string]string{"node-label": "xyz"}),
			},
		}
		namespace := Namespace{
			Metadata: ObjectMeta{
				Name: "default",
				Labels: promutil.NewLabelsFromMap(map[string]string{
					"environment": "test",
					"team":        "platform",
				}),
				Annotations: promutil.NewLabelsFromMap(map[string]string{
					"owner": "test-team",
				}),
			},
			Status: NamespaceStatus{
				Phase: "Active",
			},
		}
		for cn, ports := range args.initContainerPorts {
			pod.Spec.InitContainers = append(pod.Spec.InitContainers, Container{
				Name:          cn,
				Image:         "test-init-image",
				Ports:         ports,
				RestartPolicy: "Always",
			})
		}
		for cn, ports := range args.containerPorts {
			pod.Spec.Containers = append(pod.Spec.Containers, Container{
				Name:  cn,
				Image: "test-image",
				Ports: ports,
			})
		}
		var gw groupWatcher
		gw.m = map[string]*urlWatcher{
			"pod": {
				role: "pod",
				objectsByKey: map[string]object{
					"default/test-pod": &pod,
				},
			},
			"service": {
				role: "service",
				objectsByKey: map[string]object{
					"default/test-eps": &svc,
				},
			},
			"node": {
				role: "node",
				objectsByKey: map[string]object{
					"/test-node": &node,
				},
			},
			"namespace": {
				role: "namespace",
				objectsByKey: map[string]object{
					"/default": &namespace,
				},
			},
		}
		gw.attachNodeMetadata = true
		gw.attachNamespaceMetadata = true
		var sortedLabelss []*promutil.Labels
		gotLabels := eps.getTargetLabels(&gw)
		for _, lbs := range gotLabels {
			lbs.Sort()
			sortedLabelss = append(sortedLabelss, lbs)
		}
		if !areEqualLabelss(sortedLabelss, wantLabels) {
			t.Fatalf("unexpected labels:\ngot\n%v\nwant\n%v", sortedLabelss, wantLabels)
		}
	}

	t.Run("1 port from endpoint", func(t *testing.T) {
		f(t, testArgs{
			endpointPorts: []EndpointPort{
				{
					Name:     "web",
					Port:     8081,
					Protocol: "foobar",
				},
			},
		}, []*promutil.Labels{
			promutil.NewLabelsFromMap(map[string]string{
				"__address__": "10.13.15.15:8081",
				"__meta_kubernetes_endpoint_address_target_kind":       "Pod",
				"__meta_kubernetes_endpoint_address_target_name":       "test-pod",
				"__meta_kubernetes_endpoint_port_name":                 "web",
				"__meta_kubernetes_endpoint_port_protocol":             "foobar",
				"__meta_kubernetes_endpoint_ready":                     "true",
				"__meta_kubernetes_endpoints_name":                     "test-eps",
				"__meta_kubernetes_namespace":                          "default",
				"__meta_kubernetes_namespace_annotation_owner":         "test-team",
				"__meta_kubernetes_namespace_annotationpresent_owner":  "true",
				"__meta_kubernetes_namespace_label_environment":        "test",
				"__meta_kubernetes_namespace_label_team":               "platform",
				"__meta_kubernetes_namespace_labelpresent_environment": "true",
				"__meta_kubernetes_namespace_labelpresent_team":        "true",
				"__meta_kubernetes_node_label_node_label":              "xyz",
				"__meta_kubernetes_node_labelpresent_node_label":       "true",
				"__meta_kubernetes_node_name":                          "test-node",
				"__meta_kubernetes_pod_host_ip":                        "4.5.6.7",
				"__meta_kubernetes_pod_ip":                             "192.168.15.1",
				"__meta_kubernetes_pod_name":                           "test-pod",
				"__meta_kubernetes_pod_node_name":                      "test-node",
				"__meta_kubernetes_pod_phase":                          "abc",
				"__meta_kubernetes_pod_ready":                          "unknown",
				"__meta_kubernetes_pod_uid":                            "pod-uid",
				"__meta_kubernetes_service_cluster_ip":                 "1.2.3.4",
				"__meta_kubernetes_service_name":                       "test-eps",
				"__meta_kubernetes_service_type":                       "service-type",
			}),
		})
	})

	t.Run("1 port from endpoint and 1 from pod", func(t *testing.T) {
		f(t, testArgs{
			containerPorts: map[string][]ContainerPort{"metrics": {{
				Name:          "http-metrics",
				ContainerPort: 8428,
				Protocol:      "foobar",
			}}},
			endpointPorts: []EndpointPort{
				{
					Name:     "web",
					Port:     8081,
					Protocol: "https",
				},
			},
		}, []*promutil.Labels{
			promutil.NewLabelsFromMap(map[string]string{
				"__address__": "10.13.15.15:8081",
				"__meta_kubernetes_endpoint_address_target_kind":       "Pod",
				"__meta_kubernetes_endpoint_address_target_name":       "test-pod",
				"__meta_kubernetes_endpoint_port_name":                 "web",
				"__meta_kubernetes_endpoint_port_protocol":             "https",
				"__meta_kubernetes_endpoint_ready":                     "true",
				"__meta_kubernetes_endpoints_name":                     "test-eps",
				"__meta_kubernetes_namespace":                          "default",
				"__meta_kubernetes_namespace_annotation_owner":         "test-team",
				"__meta_kubernetes_namespace_annotationpresent_owner":  "true",
				"__meta_kubernetes_namespace_label_environment":        "test",
				"__meta_kubernetes_namespace_label_team":               "platform",
				"__meta_kubernetes_namespace_labelpresent_environment": "true",
				"__meta_kubernetes_namespace_labelpresent_team":        "true",
				"__meta_kubernetes_node_label_node_label":              "xyz",
				"__meta_kubernetes_node_labelpresent_node_label":       "true",
				"__meta_kubernetes_node_name":                          "test-node",
				"__meta_kubernetes_pod_host_ip":                        "4.5.6.7",
				"__meta_kubernetes_pod_ip":                             "192.168.15.1",
				"__meta_kubernetes_pod_name":                           "test-pod",
				"__meta_kubernetes_pod_node_name":                      "test-node",
				"__meta_kubernetes_pod_phase":                          "abc",
				"__meta_kubernetes_pod_ready":                          "unknown",
				"__meta_kubernetes_pod_uid":                            "pod-uid",
				"__meta_kubernetes_service_cluster_ip":                 "1.2.3.4",
				"__meta_kubernetes_service_name":                       "test-eps",
				"__meta_kubernetes_service_type":                       "service-type",
			}),
			promutil.NewLabelsFromMap(map[string]string{
				"__address__": "192.168.15.1:8428",
				"__meta_kubernetes_endpoint_address_target_kind":       "Pod",
				"__meta_kubernetes_endpoint_address_target_name":       "test-pod",
				"__meta_kubernetes_endpoints_name":                     "test-eps",
				"__meta_kubernetes_namespace":                          "default",
				"__meta_kubernetes_namespace_annotation_owner":         "test-team",
				"__meta_kubernetes_namespace_annotationpresent_owner":  "true",
				"__meta_kubernetes_namespace_label_environment":        "test",
				"__meta_kubernetes_namespace_label_team":               "platform",
				"__meta_kubernetes_namespace_labelpresent_environment": "true",
				"__meta_kubernetes_namespace_labelpresent_team":        "true",
				"__meta_kubernetes_node_label_node_label":              "xyz",
				"__meta_kubernetes_node_labelpresent_node_label":       "true",
				"__meta_kubernetes_node_name":                          "test-node",
				"__meta_kubernetes_pod_container_image":                "test-image",
				"__meta_kubernetes_pod_container_init":                 "false",
				"__meta_kubernetes_pod_container_name":                 "metrics",
				"__meta_kubernetes_pod_container_port_name":            "http-metrics",
				"__meta_kubernetes_pod_container_port_number":          "8428",
				"__meta_kubernetes_pod_container_port_protocol":        "foobar",
				"__meta_kubernetes_pod_host_ip":                        "4.5.6.7",
				"__meta_kubernetes_pod_ip":                             "192.168.15.1",
				"__meta_kubernetes_pod_name":                           "test-pod",
				"__meta_kubernetes_pod_node_name":                      "test-node",
				"__meta_kubernetes_pod_phase":                          "abc",
				"__meta_kubernetes_pod_ready":                          "unknown",
				"__meta_kubernetes_pod_uid":                            "pod-uid",
				"__meta_kubernetes_service_cluster_ip":                 "1.2.3.4",
				"__meta_kubernetes_service_name":                       "test-eps",
				"__meta_kubernetes_service_type":                       "service-type",
			}),
		})
	})

	t.Run("1 port from endpoint", func(t *testing.T) {
		f(t, testArgs{
			containerPorts: map[string][]ContainerPort{"metrics": {{
				Name:          "web",
				ContainerPort: 8428,
				Protocol:      "sdc",
			}}},
			endpointPorts: []EndpointPort{
				{
					Name:     "web",
					Port:     8428,
					Protocol: "xabc",
				},
			},
		}, []*promutil.Labels{
			promutil.NewLabelsFromMap(map[string]string{
				"__address__": "10.13.15.15:8428",
				"__meta_kubernetes_endpoint_address_target_kind":       "Pod",
				"__meta_kubernetes_endpoint_address_target_name":       "test-pod",
				"__meta_kubernetes_endpoint_port_name":                 "web",
				"__meta_kubernetes_endpoint_port_protocol":             "xabc",
				"__meta_kubernetes_endpoint_ready":                     "true",
				"__meta_kubernetes_endpoints_name":                     "test-eps",
				"__meta_kubernetes_namespace":                          "default",
				"__meta_kubernetes_namespace_annotation_owner":         "test-team",
				"__meta_kubernetes_namespace_annotationpresent_owner":  "true",
				"__meta_kubernetes_namespace_label_environment":        "test",
				"__meta_kubernetes_namespace_label_team":               "platform",
				"__meta_kubernetes_namespace_labelpresent_environment": "true",
				"__meta_kubernetes_namespace_labelpresent_team":        "true",
				"__meta_kubernetes_node_label_node_label":              "xyz",
				"__meta_kubernetes_node_labelpresent_node_label":       "true",
				"__meta_kubernetes_node_name":                          "test-node",
				"__meta_kubernetes_pod_container_image":                "test-image",
				"__meta_kubernetes_pod_container_init":                 "false",
				"__meta_kubernetes_pod_container_name":                 "metrics",
				"__meta_kubernetes_pod_container_port_name":            "web",
				"__meta_kubernetes_pod_container_port_number":          "8428",
				"__meta_kubernetes_pod_container_port_protocol":        "sdc",
				"__meta_kubernetes_pod_host_ip":                        "4.5.6.7",
				"__meta_kubernetes_pod_ip":                             "192.168.15.1",
				"__meta_kubernetes_pod_name":                           "test-pod",
				"__meta_kubernetes_pod_node_name":                      "test-node",
				"__meta_kubernetes_pod_phase":                          "abc",
				"__meta_kubernetes_pod_ready":                          "unknown",
				"__meta_kubernetes_pod_uid":                            "pod-uid",
				"__meta_kubernetes_service_cluster_ip":                 "1.2.3.4",
				"__meta_kubernetes_service_name":                       "test-eps",
				"__meta_kubernetes_service_type":                       "service-type",
			}),
		})
	})

	t.Run("1 init container port from endpoint", func(t *testing.T) {
		f(t, testArgs{
			initContainerPorts: map[string][]ContainerPort{"metrics": {{
				Name:          "web",
				ContainerPort: 8428,
				Protocol:      "sdc",
			}}},
			endpointPorts: []EndpointPort{
				{
					Name:     "web",
					Port:     8428,
					Protocol: "xabc",
				},
			},
		}, []*promutil.Labels{
			promutil.NewLabelsFromMap(map[string]string{
				"__address__": "10.13.15.15:8428",
				"__meta_kubernetes_endpoint_address_target_kind":       "Pod",
				"__meta_kubernetes_endpoint_address_target_name":       "test-pod",
				"__meta_kubernetes_endpoint_port_name":                 "web",
				"__meta_kubernetes_endpoint_port_protocol":             "xabc",
				"__meta_kubernetes_endpoint_ready":                     "true",
				"__meta_kubernetes_endpoints_name":                     "test-eps",
				"__meta_kubernetes_namespace":                          "default",
				"__meta_kubernetes_namespace_annotation_owner":         "test-team",
				"__meta_kubernetes_namespace_annotationpresent_owner":  "true",
				"__meta_kubernetes_namespace_label_environment":        "test",
				"__meta_kubernetes_namespace_label_team":               "platform",
				"__meta_kubernetes_namespace_labelpresent_environment": "true",
				"__meta_kubernetes_namespace_labelpresent_team":        "true",
				"__meta_kubernetes_node_label_node_label":              "xyz",
				"__meta_kubernetes_node_labelpresent_node_label":       "true",
				"__meta_kubernetes_node_name":                          "test-node",
				"__meta_kubernetes_pod_container_image":                "test-init-image",
				"__meta_kubernetes_pod_container_init":                 "true",
				"__meta_kubernetes_pod_container_name":                 "metrics",
				"__meta_kubernetes_pod_container_port_name":            "web",
				"__meta_kubernetes_pod_container_port_number":          "8428",
				"__meta_kubernetes_pod_container_port_protocol":        "sdc",
				"__meta_kubernetes_pod_host_ip":                        "4.5.6.7",
				"__meta_kubernetes_pod_ip":                             "192.168.15.1",
				"__meta_kubernetes_pod_name":                           "test-pod",
				"__meta_kubernetes_pod_node_name":                      "test-node",
				"__meta_kubernetes_pod_phase":                          "abc",
				"__meta_kubernetes_pod_ready":                          "unknown",
				"__meta_kubernetes_pod_uid":                            "pod-uid",
				"__meta_kubernetes_service_cluster_ip":                 "1.2.3.4",
				"__meta_kubernetes_service_name":                       "test-eps",
				"__meta_kubernetes_service_type":                       "service-type",
			}),
		})
	})
}

func TestGetEndpointsLabelsPodInOtherNamespace(t *testing.T) {
	// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/11798
	eps := Endpoints{
		Metadata: ObjectMeta{
			Name:      "demo",
			Namespace: "ns-a",
		},
		Subsets: []EndpointSubset{
			{
				Addresses: []EndpointAddress{
					{
						IP: "10.1.2.3",
						TargetRef: ObjectReference{
							Kind:      "Pod",
							Namespace: "ns-b",
							Name:      "demo-backend",
						},
					},
				},
				Ports: []EndpointPort{
					{
						Name: "http",
						Port: 8080,
					},
				},
			},
		},
	}
	gw := newTestGroupWatcherWithPodInOtherNamespace()

	f := func(withService bool) {
		t.Helper()
		if !withService {
			delete(gw.m["service"].objectsByKey, "ns-a/demo")
		}
		ms := eps.getTargetLabels(gw)
		if len(ms) != 2 {
			t.Fatalf("unexpected number of targets; got %d; want 2", len(ms))
		}
		for _, m := range ms {
			checkNamespaceLabelsFromEndpoints(t, m)
		}
	}

	f(true)
	f(false)
}

// newTestGroupWatcherWithPodInOtherNamespace returns a groupWatcher with the service ns-a/demo
// and the pod ns-b/demo-backend, which exposes the endpoint port 8080 and an extra port 9090.
func newTestGroupWatcherWithPodInOtherNamespace() *groupWatcher {
	newNamespace := func(name, team string) *Namespace {
		return &Namespace{
			Metadata: ObjectMeta{
				Name:   name,
				Labels: promutil.NewLabelsFromMap(map[string]string{"team": team}),
			},
		}
	}
	pod := &Pod{
		Metadata: ObjectMeta{
			Name:      "demo-backend",
			Namespace: "ns-b",
		},
		Spec: PodSpec{
			Containers: []Container{
				{
					Name: "backend",
					Ports: []ContainerPort{
						{Name: "http", ContainerPort: 8080},
						{Name: "metrics", ContainerPort: 9090},
					},
				},
			},
		},
		Status: PodStatus{
			PodIP: "10.1.2.3",
		},
	}
	svc := &Service{
		Metadata: ObjectMeta{
			Name:      "demo",
			Namespace: "ns-a",
		},
	}
	var gw groupWatcher
	gw.m = map[string]*urlWatcher{
		"pod": {
			role: "pod",
			objectsByKey: map[string]object{
				"ns-b/demo-backend": pod,
			},
		},
		"service": {
			role: "service",
			objectsByKey: map[string]object{
				"ns-a/demo": svc,
			},
		},
		"namespace": {
			role: "namespace",
			objectsByKey: map[string]object{
				"/ns-a": newNamespace("ns-a", "team-a"),
				"/ns-b": newNamespace("ns-b", "team-b"),
			},
		},
	}
	gw.attachNamespaceMetadata = true
	return &gw
}

func checkNamespaceLabelsFromEndpoints(t *testing.T, m *promutil.Labels) {
	t.Helper()
	m.RemoveDuplicates()
	if v := m.Get("__meta_kubernetes_namespace"); v != "ns-a" {
		t.Fatalf("unexpected __meta_kubernetes_namespace for %s; got %q; want %q", m, v, "ns-a")
	}
	if v := m.Get("__meta_kubernetes_namespace_label_team"); v != "team-a" {
		t.Fatalf("unexpected __meta_kubernetes_namespace_label_team for %s; got %q; want %q", m, v, "team-a")
	}
	if v := m.Get("__meta_kubernetes_pod_name"); v != "demo-backend" {
		t.Fatalf("unexpected __meta_kubernetes_pod_name for %s; got %q; want %q", m, v, "demo-backend")
	}
}

func TestGetEndpointsLabelsMissingPod(t *testing.T) {
	newEndpoints := func(targetRef ObjectReference, ready bool) Endpoints {
		addr := EndpointAddress{
			IP:        "10.13.15.15",
			TargetRef: targetRef,
		}
		subset := EndpointSubset{
			Ports: []EndpointPort{
				{
					Name:     "http",
					Port:     8080,
					Protocol: "TCP",
				},
			},
		}
		if ready {
			subset.Addresses = []EndpointAddress{addr}
		} else {
			subset.NotReadyAddresses = []EndpointAddress{addr}
		}
		return Endpoints{
			Metadata: ObjectMeta{
				Name:      "test-eps",
				Namespace: "default",
			},
			Subsets: []EndpointSubset{subset},
		}
	}

	podRef := ObjectReference{
		Kind:      "Pod",
		Namespace: "default",
		Name:      "test-pod",
	}

	f := func(t *testing.T, eps Endpoints, namespaces []string, selectors []Selector, wantTargets int) {
		t.Helper()
		gw := &groupWatcher{
			namespaces: namespaces,
			selectors:  selectors,
			m: map[string]*urlWatcher{
				"pod": {
					role:         "pod",
					objectsByKey: map[string]object{},
				},
			},
		}
		ms := eps.getTargetLabels(gw)
		if len(ms) != wantTargets {
			t.Fatalf("unexpected number of targets; got %d; want %d", len(ms), wantTargets)
		}
		if wantTargets > 0 && ms[0].Get("__meta_kubernetes_pod_name") != "" {
			t.Fatalf("unexpected pod label when pod is missing: %s", ms[0])
		}
	}

	t.Run("wait for missing pod", func(t *testing.T) {
		eps := newEndpoints(podRef, true)
		gw := &groupWatcher{
			m: map[string]*urlWatcher{
				"pod": {
					role:         "pod",
					objectsByKey: map[string]object{},
				},
			},
		}
		if ms := eps.getTargetLabels(gw); len(ms) != 0 {
			t.Fatalf("expected no targets while pod is missing; got %d", len(ms))
		}
		gw.m["pod"].objectsByKey["default/test-pod"] = &Pod{
			Metadata: ObjectMeta{
				Name:      "test-pod",
				Namespace: "default",
			},
			Status: PodStatus{
				PodIP: "10.13.15.15",
			},
		}
		ms := eps.getTargetLabels(gw)
		if len(ms) != 1 {
			t.Fatalf("unexpected number of targets after pod arrives; got %d; want 1", len(ms))
		}
		if got := ms[0].Get("__meta_kubernetes_pod_name"); got != "test-pod" {
			t.Fatalf("unexpected __meta_kubernetes_pod_name; got %q; want %q", got, "test-pod")
		}
	})

	t.Run("wait for missing pod in notReadyAddresses", func(t *testing.T) {
		f(t, newEndpoints(podRef, false), nil, nil, 0)
	})

	t.Run("wait for missing pod in watched namespace", func(t *testing.T) {
		f(t, newEndpoints(podRef, true), []string{"default"}, nil, 0)
	})

	t.Run("do not wait for missing pod in unwatched namespace", func(t *testing.T) {
		f(t, newEndpoints(podRef, true), []string{"other"}, nil, 1)
	})

	t.Run("do not wait when pod label selector is set", func(t *testing.T) {
		f(t, newEndpoints(podRef, true), nil, []Selector{{Role: "pod", Label: "app=web"}}, 1)
	})

	t.Run("do not wait when pod field selector is set", func(t *testing.T) {
		f(t, newEndpoints(podRef, true), nil, []Selector{{Role: "pod", Field: "status.phase=Running"}}, 1)
	})

	t.Run("wait when only non-pod selector is set", func(t *testing.T) {
		f(t, newEndpoints(podRef, true), nil, []Selector{{Role: "endpoints", Label: "app=web"}}, 0)
	})

	t.Run("do not wait for non-pod targetRef", func(t *testing.T) {
		f(t, newEndpoints(ObjectReference{Kind: "Node", Name: "node-1"}, true), nil, nil, 1)
		f(t, newEndpoints(ObjectReference{}, true), nil, nil, 1)
	})
}
