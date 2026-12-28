package hosttags

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"cloud.google.com/go/compute/metadata"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

const discoveryTimeout = time.Second

// EC2PublicIPv4 reads the address mapped by EC2 outside the guest network.
func EC2PublicIPv4(ctx context.Context) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := imds.New(imds.Options{EnableFallback: aws.FalseTernary})
	response, err := client.GetMetadata(ctx, &imds.GetMetadataInput{Path: "public-ipv4"})
	if err != nil {
		return netip.Addr{}, fmt.Errorf("read EC2 public IPv4 address: %w", err)
	}
	defer response.Content.Close()
	body, err := io.ReadAll(response.Content)
	if err != nil {
		return netip.Addr{}, err
	}
	address, err := netip.ParseAddr(strings.TrimSpace(string(body)))
	if err != nil || !address.Is4() {
		return netip.Addr{}, fmt.Errorf("invalid EC2 public IPv4 address")
	}
	return address, nil
}

// EC2VPCNetworks reads the VPC ranges of each EC2 network interface via IMDSv2.
func EC2VPCNetworks(ctx context.Context) ([]netip.Prefix, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := imds.New(imds.Options{EnableFallback: aws.FalseTernary})
	macs, err := ec2MetadataFields(ctx, client, "network/interfaces/macs/")
	if err != nil {
		return nil, err
	}
	if len(macs) == 0 {
		return nil, errors.New("EC2 metadata has no network interfaces")
	}
	var prefixes []netip.Prefix
	for _, entry := range macs {
		mac, err := net.ParseMAC(strings.TrimSuffix(entry, "/"))
		if err != nil || len(mac) != 6 {
			return nil, errors.New("EC2 metadata has an invalid interface MAC address")
		}
		base := "network/interfaces/macs/" + mac.String() + "/"
		for _, family := range []string{"ipv4", "ipv6"} {
			ranges, err := ec2MetadataFields(ctx, client, base+"vpc-"+family+"-cidr-blocks")
			var response *smithyhttp.ResponseError
			if family == "ipv6" && errors.As(err, &response) && response.HTTPStatusCode() == http.StatusNotFound {
				continue
			}
			if err != nil {
				return nil, err
			}
			if family == "ipv4" && len(ranges) == 0 {
				return nil, errors.New("EC2 metadata has no IPv4 VPC ranges")
			}
			for _, cidr := range ranges {
				prefix, err := netip.ParsePrefix(cidr)
				if err != nil || prefix.Addr().Is4In6() || prefix.Addr().Is4() != (family == "ipv4") {
					return nil, fmt.Errorf("EC2 metadata has an invalid VPC range: %q", cidr)
				}
				prefixes = append(prefixes, prefix.Masked())
			}
		}
	}
	return prefixes, nil
}

func ec2MetadataFields(ctx context.Context, client *imds.Client, path string) ([]string, error) {
	response, err := client.GetMetadata(ctx, &imds.GetMetadataInput{Path: path})
	if err != nil {
		return nil, fmt.Errorf("read EC2 metadata %s: %w", path, err)
	}
	defer response.Content.Close()
	body, err := io.ReadAll(response.Content)
	if err != nil {
		return nil, fmt.Errorf("read EC2 metadata %s: %w", path, err)
	}
	return strings.Fields(string(body)), nil
}

func FromEC2(ctx context.Context) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	return fromEC2(ctx, imds.New(imds.Options{EnableFallback: aws.FalseTernary}))
}

func fromEC2(ctx context.Context, client *imds.Client) (map[string]string, error) {
	identity, err := client.GetInstanceIdentityDocument(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("read EC2 instance identity: %w", err)
	}
	if identity.InstanceID == "" {
		return nil, fmt.Errorf("EC2 instance identity has no instance ID")
	}
	return map[string]string{
		"ec2_instance_id":   identity.InstanceID,
		"ec2_instance_type": identity.InstanceType,
		"ec2_ami_id":        identity.ImageID,
		"ec2_region":        identity.Region,
	}, nil
}

func FromGCP(ctx context.Context) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	return fromGCP(ctx, metadata.NewClient(nil))
}

func fromGCP(ctx context.Context, client *metadata.Client) (map[string]string, error) {
	instanceID, err := client.InstanceIDWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("read Google Cloud instance ID: %w", err)
	}
	if instanceID == "" {
		return nil, fmt.Errorf("Google Cloud metadata has no instance ID")
	}
	tags := map[string]string{"gcp_instance_id": instanceID}
	if projectID, err := client.ProjectIDWithContext(ctx); err == nil {
		tags["gcp_project_id"] = projectID
	}
	if zone, err := client.ZoneWithContext(ctx); err == nil {
		tags["gcp_zone"] = zone
	}
	return tags, nil
}
