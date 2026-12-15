package ec2

import (
	"reflect"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promscrape/discoveryutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promutil"
)

func TestDescribeAvailabilityZonesResponse(t *testing.T) {
	data := `<DescribeAvailabilityZonesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/">
    <requestId>e23c5a54-a29c-43ee-8b55-0c13c26e9e01</requestId>
    <availabilityZoneInfo>
        <item>
            <optInStatus>opt-in-not-required</optInStatus>
            <zoneName>us-west-2a</zoneName>
            <zoneId>usw2-az1</zoneId>
            <zoneState>available</zoneState>
            <regionName>us-west-2</regionName>
            <messageSet/>
            <NetworkBorderGroup>us-west-2-lax-1</NetworkBorderGroup>
        </item>
        <item>
            <groupName>us-west-2</groupName>
            <optInStatus>opt-in-not-required</optInStatus>
            <zoneName>us-west-2b</zoneName>
            <zoneId>usw2-az2</zoneId>
            <zoneState>available</zoneState>
            <regionName>us-west-2</regionName>
            <messageSet/>
            <NetworkBorderGroup>us-west-2-lax-1</NetworkBorderGroup>
        </item>
    </availabilityZoneInfo>
</DescribeAvailabilityZonesResponse>
`

	azr, err := parseAvailabilityZonesResponse([]byte(data))
	if err != nil {
		t.Fatalf("unexpected error when parsing data: %s", err)
	}
	azrExpected := &AvailabilityZonesResponse{
		AvailabilityZoneInfo: AvailabilityZoneInfo{
			Items: []AvailabilityZone{
				{
					ZoneName: "us-west-2a",
					ZoneID:   "usw2-az1",
				},
				{
					ZoneName: "us-west-2b",
					ZoneID:   "usw2-az2",
				},
			},
		},
	}
	if !reflect.DeepEqual(azr, azrExpected) {
		t.Fatalf("unexpected DescribeAvailabilityZonesResponse parsed;\ngot\n%+v\nwant\n%+v", azr, azrExpected)
	}
}

func TestParseInstancesResponse(t *testing.T) {
	data := `<?xml version="1.0" encoding="UTF-8"?>
<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2013-10-15/">
    <requestId>98667f8e-7fb6-441b-a612-41c6268c6399</requestId>
    <reservationSet>
        <item>
            <reservationId>r-05534f81f74ea7036</reservationId>
            <ownerId>793614593844</ownerId>
            <groupSet/>
            <instancesSet>
                <item>
                    <instanceId>i-0e730b692d9c15460</instanceId>
                    <imageId>ami-0eb89db7593b5d434</imageId>
                    <instanceState>
                        <code>16</code>
                        <name>running</name>
                    </instanceState>
                    <privateDnsName>ip-172-31-11-152.eu-west-2.compute.internal</privateDnsName>
                    <dnsName>ec2-3-8-232-141.eu-west-2.compute.amazonaws.com</dnsName>
                    <reason/>
                    <keyName>my-laptop</keyName>
                    <amiLaunchIndex>0</amiLaunchIndex>
                    <productCodes/>
                    <instanceType>t2.micro</instanceType>
                    <launchTime>2020-04-27T09:19:26.000Z</launchTime>
                    <placement>
                        <availabilityZone>eu-west-2c</availabilityZone>
                        <groupName/>
                        <tenancy>default</tenancy>
                    </placement>
                    <monitoring>
                        <state>disabled</state>
                    </monitoring>
                    <subnetId>subnet-57044c3e</subnetId>
                    <vpcId>vpc-f1eaad99</vpcId>
                    <privateIpAddress>172.31.11.152</privateIpAddress>
                    <ipAddress>3.8.232.141</ipAddress>
                    <sourceDestCheck>true</sourceDestCheck>
                    <groupSet>
                        <item>
                            <groupId>sg-05d74e4e8551bd020</groupId>
                            <groupName>launch-wizard-1</groupName>
                        </item>
                    </groupSet>
                    <architecture>x86_64</architecture>
                    <rootDeviceType>ebs</rootDeviceType>
                    <rootDeviceName>/dev/sda1</rootDeviceName>
                    <blockDeviceMapping>
                        <item>
                            <deviceName>/dev/sda1</deviceName>
                            <ebs>
                                <volumeId>vol-0153ef24058482522</volumeId>
                                <status>attached</status>
                                <attachTime>2020-04-27T09:19:27.000Z</attachTime>
                                <deleteOnTermination>true</deleteOnTermination>
                            </ebs>
                        </item>
                    </blockDeviceMapping>
                    <virtualizationType>hvm</virtualizationType>
                    <clientToken/>
                    <tagSet>
                        <item>
                            <key>foo</key>
                            <value>bar</value>
                        </item>
                    </tagSet>
                    <hypervisor>xen</hypervisor>
                    <networkInterfaceSet>
                        <item>
                            <networkInterfaceId>eni-01d7b338ea037a60b</networkInterfaceId>
                            <subnetId>subnet-57044c3e</subnetId>
                            <vpcId>vpc-f1eaad99</vpcId>
                            <description/>
                            <ownerId>793614593844</ownerId>
                            <status>in-use</status>
                            <macAddress>02:3b:63:46:13:9a</macAddress>
                            <privateIpAddress>172.31.11.152</privateIpAddress>
                            <privateDnsName>ip-172-31-11-152.eu-west-2.compute.internal</privateDnsName>
                            <sourceDestCheck>true</sourceDestCheck>
                            <groupSet>
                                <item>
                                    <groupId>sg-05d74e4e8551bd020</groupId>
                                    <groupName>launch-wizard-1</groupName>
                                </item>
                            </groupSet>
                            <attachment>
                                <attachmentId>eni-attach-030cc2cdffe745682</attachmentId>
                                <deviceIndex>0</deviceIndex>
                                <status>attached</status>
                                <attachTime>2020-04-27T09:19:26.000Z</attachTime>
                                <deleteOnTermination>true</deleteOnTermination>
                            </attachment>
                            <association>
                                <publicIp>3.8.232.141</publicIp>
                                <publicDnsName>ec2-3-8-232-141.eu-west-2.compute.amazonaws.com</publicDnsName>
                                <ipOwnerId>amazon</ipOwnerId>
                            </association>
                            <privateIpAddressesSet>
                                <item>
                                    <privateIpAddress>172.31.11.152</privateIpAddress>
                                    <privateDnsName>ip-172-31-11-152.eu-west-2.compute.internal</privateDnsName>
                                    <primary>true</primary>
                                    <association>
                                    <publicIp>3.8.232.141</publicIp>
                                    <publicDnsName>ec2-3-8-232-141.eu-west-2.compute.amazonaws.com</publicDnsName>
                                    <ipOwnerId>amazon</ipOwnerId>
                                    </association>
                                </item>
                            </privateIpAddressesSet>
							<ipv6AddressesSet>
								<item>
									<ipv6Address>2001:db8:cfc3:103c:fd0f:b3a5:cdd0:a4b2</ipv6Address>
									<isPrimaryIpv6>true</isPrimaryIpv6>
								</item>
								<item>
									<ipv6Address>2001:db8:6fd7:fc29:64a3:dbea:2232:abc7</ipv6Address>
									<isPrimaryIpv6>false</isPrimaryIpv6>
								</item>
							</ipv6AddressesSet>
                        </item>
                        <item>
                            <networkInterfaceId>eni-b6d6b8557400796ab</networkInterfaceId>
                            <subnetId>subnet-57044c3e</subnetId>
                            <vpcId>vpc-f1eaad99</vpcId>
                            <description/>
                            <ownerId>793614593844</ownerId>
                            <status>in-use</status>
                            <macAddress>e4:d7:52:da:44:16</macAddress>
                            <privateIpAddress/>
                            <groupSet>
                                <item>
                                    <groupId>sg-05d74e4e8551bd020</groupId>
                                    <groupName>launch-wizard-1</groupName>
                                </item>
                            </groupSet>
                            <attachment>
                                <attachmentId>eni-attach-36975bf35a621e5a0</attachmentId>
                                <deviceIndex>3</deviceIndex>
                                <status>attached</status>
                                <attachTime>2020-04-27T09:19:26.000Z</attachTime>
                                <deleteOnTermination>false</deleteOnTermination>
                                <networkCardIndex>0</networkCardIndex>
                            </attachment>
							<privateIpAddressesSet/>
							<ipv6AddressesSet>
								<item>
									<ipv6Address>2001:db8:b2eb:7c33:af23:6a89:312a:4694</ipv6Address>
									<isPrimaryIpv6>true</isPrimaryIpv6>
								</item>
								<item>
									<ipv6Address>2001:db8:3ab:1f77:f609:6ea:ecf0:86c1</ipv6Address>
									<isPrimaryIpv6>false</isPrimaryIpv6>
								</item>
							</ipv6AddressesSet>
                            <interfaceType>interface</interfaceType>
                            <operator>
                               <managed>false</managed>
                            </operator>
                        </item>
                    </networkInterfaceSet>
                    <ebsOptimized>false</ebsOptimized>
                    <instanceLifecycle>spot</instanceLifecycle>
                    <platform>windows</platform>
                    <ipv6Address>2001:db8:35e1:5a80:8dcb:7cda:a7e1:cbb7</ipv6Address>
                </item>
            </instancesSet>
        </item>
    </reservationSet>
</DescribeInstancesResponse>
`
	ir, err := parseInstancesResponse([]byte(data))
	if err != nil {
		t.Fatalf("unexpected error when parsing data: %s", err)
	}
	irExpected := &InstancesResponse{
		ReservationSet: ReservationSet{
			Items: []Reservation{
				{
					OwnerID: "793614593844",
					InstanceSet: InstanceSet{
						Items: []Instance{
							{
								PrivateIPAddress: "172.31.11.152",
								Architecture:     "x86_64",
								Placement: Placement{
									AvailabilityZone: "eu-west-2c",
								},
								ID:        "i-0e730b692d9c15460",
								ImageID:   "ami-0eb89db7593b5d434",
								Lifecycle: "spot",
								State: InstanceState{
									Name: "running",
								},
								Type:            "t2.micro",
								Platform:        "windows",
								SubnetID:        "subnet-57044c3e",
								PrivateDNSName:  "ip-172-31-11-152.eu-west-2.compute.internal",
								PublicDNSName:   "ec2-3-8-232-141.eu-west-2.compute.amazonaws.com",
								PublicIPAddress: "3.8.232.141",
								VPCID:           "vpc-f1eaad99",
								NetworkInterfaceSet: NetworkInterfaceSet{
									Items: []NetworkInterface{
										{
											SubnetID: "subnet-57044c3e",
											Attachment: NetworkInterfaceAttachment{
												AttachmentID: "eni-attach-030cc2cdffe745682",
												DeviceIndex:  0,
											},
											IPv6AddressesSet: Ipv6AddressesSet{
												Items: []InstanceIPv6Address{
													{
														IPv6Address:   "2001:db8:cfc3:103c:fd0f:b3a5:cdd0:a4b2",
														IsPrimaryIPv6: true,
													},
													{
														IPv6Address:   "2001:db8:6fd7:fc29:64a3:dbea:2232:abc7",
														IsPrimaryIPv6: false,
													},
												},
											},
										},
										{
											SubnetID: "subnet-57044c3e",
											Attachment: NetworkInterfaceAttachment{
												AttachmentID: "eni-attach-36975bf35a621e5a0",
												DeviceIndex:  3,
											},
											IPv6AddressesSet: Ipv6AddressesSet{
												Items: []InstanceIPv6Address{
													{
														IPv6Address:   "2001:db8:b2eb:7c33:af23:6a89:312a:4694",
														IsPrimaryIPv6: true,
													},
													{
														IPv6Address:   "2001:db8:3ab:1f77:f609:6ea:ecf0:86c1",
														IsPrimaryIPv6: false,
													},
												},
											},
										},
									},
								},
								TagSet: TagSet{
									Items: []Tag{
										{
											Key:   "foo",
											Value: "bar",
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	if !reflect.DeepEqual(ir, irExpected) {
		t.Fatalf("unexpected InstancesResponse parsed;\ngot\n%+v\nwant\n%+v", ir, irExpected)
	}

	rs := ir.ReservationSet.Items[0]
	ownerID := rs.OwnerID
	port := 423
	inst := rs.InstanceSet.Items[0]
	labelss := inst.appendTargetLabels(nil, ownerID, "region-a", port, map[string]string{
		"eu-west-2c": "foobar-zone",
	})
	expectedLabels := []*promutil.Labels{
		promutil.NewLabelsFromMap(map[string]string{
			"__address__":                       "172.31.11.152:423",
			"__meta_ec2_architecture":           "x86_64",
			"__meta_ec2_availability_zone":      "eu-west-2c",
			"__meta_ec2_availability_zone_id":   "foobar-zone",
			"__meta_ec2_default_ipv6_address":   "2001:db8:cfc3:103c:fd0f:b3a5:cdd0:a4b2",
			"__meta_ec2_ami":                    "ami-0eb89db7593b5d434",
			"__meta_ec2_instance_id":            "i-0e730b692d9c15460",
			"__meta_ec2_instance_lifecycle":     "spot",
			"__meta_ec2_instance_state":         "running",
			"__meta_ec2_instance_type":          "t2.micro",
			"__meta_ec2_ipv6_addresses":         ",2001:db8:cfc3:103c:fd0f:b3a5:cdd0:a4b2,2001:db8:6fd7:fc29:64a3:dbea:2232:abc7,2001:db8:b2eb:7c33:af23:6a89:312a:4694,2001:db8:3ab:1f77:f609:6ea:ecf0:86c1,",
			"__meta_ec2_owner_id":               "793614593844",
			"__meta_ec2_platform":               "windows",
			"__meta_ec2_primary_ipv6_addresses": ",2001:db8:cfc3:103c:fd0f:b3a5:cdd0:a4b2,,,2001:db8:b2eb:7c33:af23:6a89:312a:4694,",
			"__meta_ec2_primary_subnet_id":      "subnet-57044c3e",
			"__meta_ec2_private_dns_name":       "ip-172-31-11-152.eu-west-2.compute.internal",
			"__meta_ec2_private_ip":             "172.31.11.152",
			"__meta_ec2_public_dns_name":        "ec2-3-8-232-141.eu-west-2.compute.amazonaws.com",
			"__meta_ec2_public_ip":              "3.8.232.141",
			"__meta_ec2_region":                 "region-a",
			"__meta_ec2_subnet_id":              ",subnet-57044c3e,",
			"__meta_ec2_tag_foo":                "bar",
			"__meta_ec2_vpc_id":                 "vpc-f1eaad99",
		}),
	}
	discoveryutil.TestEqualLabelss(t, labelss, expectedLabels)
}

func TestParseInstancesResponseIPv6Only(t *testing.T) {
	data := `<?xml version="1.0" encoding="UTF-8"?>
<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/">
    <reservationSet>
        <item>
            <ownerId>793614593844</ownerId>
            <instancesSet>
                <item>
                    <instanceId>i-0e730b692d9c15460</instanceId>
                    <instanceState>
                        <code>16</code>
                        <name>running</name>
                    </instanceState>
                    <placement>
                        <availabilityZone>eu-west-2c</availabilityZone>
                    </placement>
                    <subnetId>subnet-57044c3e</subnetId>
                    <vpcId>vpc-f1eaad99</vpcId>
                    <ipv6Address>2001:db8:1:2::10</ipv6Address>
                    <networkInterfaceSet>
                        <item>
                            <subnetId>subnet-57044c3e</subnetId>
                            <attachment>
                                <attachmentId>eni-attach-0a1b2c3d4e5f60718</attachmentId>
                                <deviceIndex>0</deviceIndex>
                            </attachment>
                            <ipv6AddressesSet>
                                <item>
                                    <ipv6Address>2001:db8:1:2::11</ipv6Address>
                                    <isPrimaryIpv6>false</isPrimaryIpv6>
                                </item>
                                <item>
                                    <ipv6Address>2001:db8:1:2::10</ipv6Address>
                                    <isPrimaryIpv6>true</isPrimaryIpv6>
                                </item>
                            </ipv6AddressesSet>
                        </item>
                    </networkInterfaceSet>
                </item>
            </instancesSet>
        </item>
    </reservationSet>
</DescribeInstancesResponse>
`
	ir, err := parseInstancesResponse([]byte(data))
	if err != nil {
		t.Fatalf("unexpected error when parsing data: %s", err)
	}
	rs := ir.ReservationSet.Items[0]
	labelss := rs.InstanceSet.Items[0].appendTargetLabels(nil, rs.OwnerID, "region-a", 9100, nil)
	expectedLabels := []*promutil.Labels{
		promutil.NewLabelsFromMap(map[string]string{
			"__address__":                       "[2001:db8:1:2::10]:9100",
			"__meta_ec2_ami":                    "",
			"__meta_ec2_architecture":           "",
			"__meta_ec2_availability_zone":      "eu-west-2c",
			"__meta_ec2_availability_zone_id":   "",
			"__meta_ec2_default_ipv6_address":   "2001:db8:1:2::10",
			"__meta_ec2_instance_id":            "i-0e730b692d9c15460",
			"__meta_ec2_instance_lifecycle":     "",
			"__meta_ec2_instance_state":         "running",
			"__meta_ec2_instance_type":          "",
			"__meta_ec2_ipv6_addresses":         ",2001:db8:1:2::11,2001:db8:1:2::10,",
			"__meta_ec2_owner_id":               "793614593844",
			"__meta_ec2_platform":               "",
			"__meta_ec2_primary_ipv6_addresses": ",2001:db8:1:2::10,",
			"__meta_ec2_primary_subnet_id":      "subnet-57044c3e",
			"__meta_ec2_private_dns_name":       "",
			"__meta_ec2_private_ip":             "",
			"__meta_ec2_public_dns_name":        "",
			"__meta_ec2_public_ip":              "",
			"__meta_ec2_region":                 "region-a",
			"__meta_ec2_subnet_id":              ",subnet-57044c3e,",
			"__meta_ec2_vpc_id":                 "vpc-f1eaad99",
		}),
	}
	discoveryutil.TestEqualLabelss(t, labelss, expectedLabels)
}

func TestInstanceGetIPv6Addresses(t *testing.T) {
	f := func(nis []NetworkInterface, defaultExpected string, primaryExpected, allExpected []string) {
		t.Helper()

		inst := Instance{
			VPCID: "vpc-1",
			NetworkInterfaceSet: NetworkInterfaceSet{
				Items: nis,
			},
		}
		defaultIPv6Addr, primaryIPv6Addrs, ipv6Addrs := inst.getIPv6Addresses()
		if defaultIPv6Addr != defaultExpected {
			t.Fatalf("unexpected default IPv6 address; got %q; want %q", defaultIPv6Addr, defaultExpected)
		}
		if !reflect.DeepEqual(primaryIPv6Addrs, primaryExpected) {
			t.Fatalf("unexpected primary IPv6 addresses; got %q; want %q", primaryIPv6Addrs, primaryExpected)
		}
		if !reflect.DeepEqual(ipv6Addrs, allExpected) {
			t.Fatalf("unexpected IPv6 addresses; got %q; want %q", ipv6Addrs, allExpected)
		}
	}
	ni := func(subnetID string, deviceIndex int, addrs ...InstanceIPv6Address) NetworkInterface {
		var attachment NetworkInterfaceAttachment
		if deviceIndex >= 0 {
			attachment = NetworkInterfaceAttachment{
				AttachmentID: "some-id",
				DeviceIndex:  deviceIndex,
			}
		}
		return NetworkInterface{
			SubnetID:   subnetID,
			Attachment: attachment,
			IPv6AddressesSet: Ipv6AddressesSet{
				Items: addrs,
			},
		}
	}
	primary := func(addr string) InstanceIPv6Address {
		return InstanceIPv6Address{IPv6Address: addr, IsPrimaryIPv6: true}
	}
	secondary := func(addr string) InstanceIPv6Address {
		return InstanceIPv6Address{IPv6Address: addr}
	}

	// no network interfaces
	f(nil, "", nil, nil)

	// no IPv6 addresses
	f([]NetworkInterface{ni("subnet-1", 0)}, "", nil, nil)

	// no primary IPv6 address: the first IPv6 address is the default
	f([]NetworkInterface{
		ni("subnet-1", 0, secondary("2001:db8::1"), secondary("2001:db8::2")),
	}, "2001:db8::1", nil, []string{"2001:db8::1", "2001:db8::2"})

	// the primary IPv6 address takes precedence over other addresses
	f([]NetworkInterface{
		ni("subnet-1", 0, secondary("2001:db8::1"), primary("2001:db8::2")),
	}, "2001:db8::2", []string{"2001:db8::2"}, []string{"2001:db8::1", "2001:db8::2"})

	// primary IPv6 addresses are placed at their device index
	f([]NetworkInterface{
		ni("subnet-1", 2, primary("2001:db8::2")),
		ni("subnet-1", 1, primary("2001:db8::1")),
	}, "2001:db8::1", []string{"", "2001:db8::1", "2001:db8::2"}, []string{"2001:db8::2", "2001:db8::1"})

	// primary IPv6 addresses without device index are not primary
	f([]NetworkInterface{
		ni("subnet-1", -1, primary("2001:db8::1")),
		ni("subnet-1", -1, primary("2001:db8::2")),
	}, "2001:db8::1", nil, []string{"2001:db8::1", "2001:db8::2"})

	// network interfaces without subnet and empty addresses are skipped
	f([]NetworkInterface{
		ni("", 0, primary("2001:db8::1")),
		ni("subnet-1", 1, primary("")),
	}, "", nil, nil)
}

func TestInstanceAppendTargetLabelsAddress(t *testing.T) {
	f := func(inst Instance, addrExpected string) {
		t.Helper()

		labelss := inst.appendTargetLabels(nil, "owner-1", "region-a", 80, nil)
		if addrExpected == "" {
			if len(labelss) != 0 {
				t.Fatalf("expected no targets; got %d", len(labelss))
			}
			return
		}
		if len(labelss) != 1 {
			t.Fatalf("expected 1 target; got %d", len(labelss))
		}
		if addr := labelss[0].Get("__address__"); addr != addrExpected {
			t.Fatalf("unexpected __address__; got %q; want %q", addr, addrExpected)
		}
	}
	ipv6NI := NetworkInterface{
		SubnetID: "subnet-1",
		Attachment: NetworkInterfaceAttachment{
			AttachmentID: "eni-attach-1",
			DeviceIndex:  0,
		},
		IPv6AddressesSet: Ipv6AddressesSet{
			Items: []InstanceIPv6Address{
				{IPv6Address: "2001:db8::1", IsPrimaryIPv6: true},
			},
		},
	}

	// no IPv4 and no IPv6 addresses
	f(Instance{VPCID: "vpc-1"}, "")

	// IPv6-only
	f(Instance{
		VPCID:               "vpc-1",
		NetworkInterfaceSet: NetworkInterfaceSet{Items: []NetworkInterface{ipv6NI}},
	}, "[2001:db8::1]:80")

	// dual-stack instance
	f(Instance{
		PrivateIPAddress:    "10.0.0.1",
		VPCID:               "vpc-1",
		NetworkInterfaceSet: NetworkInterfaceSet{Items: []NetworkInterface{ipv6NI}},
	}, "10.0.0.1:80")
}
