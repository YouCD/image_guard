package guard

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/docker/docker/api/types/network"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/youcd/toolkit/docker"
	"github.com/youcd/toolkit/log"
)

var (
	ErrGetRemoteImage        = errors.New("get remote image error")
	ErrInvalidRegistryMirror = errors.New("invalid registry mirror")
)

type (
	imageInfo struct {
		ImageCreate time.Time
		Repository  string
		Reference   name.Reference
		ImageID     string
	}
	containerInfo struct {
		Name            string
		CurrentImage    *imageInfo
		RemoteImages    []*imageInfo
		RegistryMirrors []string
	}
	Guard struct {
		*docker.Docker
		containers []string
	}
)

var defaultTransport = &http.Transport{
	Proxy: http.ProxyFromEnvironment,
	DialContext: (&net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext,
	ForceAttemptHTTP2:     true,
	MaxIdleConns:          100,
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
	ExpectContinueTimeout: 1 * time.Second,
	MaxIdleConnsPerHost:   50,
	TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, // #nosec G402 -- registry mirrors may use self-signed certs
	},
}

func NewGuard(ctx context.Context, containers []string) (*Guard, error) {
	d, err := docker.NewDocker(ctx)
	if err != nil {
		return nil, fmt.Errorf("docker.NewDocker: %w", err)
	}

	if len(containers) == 0 {
		cl, err := d.ContainerList(ctx)
		if err != nil {
			log.WithCtx(ctx).Errorf("get container list error: %v", err)
			return nil, fmt.Errorf("ContainerList: %w", err)
		}
		for _, c := range cl {
			containers = append(containers, strings.TrimPrefix(c.Names[0], "/"))
		}
	}
	log.WithCtx(ctx).Infof("watch containers: %s", strings.Join(containers, ","))
	return &Guard{Docker: d, containers: containers}, nil
}

func (g *Guard) UpdateContainerImage(ctx context.Context, name, image string) error {
	inspect, err := g.Inspect(ctx, name)
	if err != nil {
		return fmt.Errorf("Guard.Inspect: %w", err)
	}
	if err := g.ContainerRemove(ctx, name); err != nil {
		return fmt.Errorf("ContainerRemove: %w", err)
	}
	inspect.Config.Image = image

	nets := make(map[string]*network.EndpointSettings)
	for n := range inspect.NetworkSettings.Networks {
		nets[n] = &network.EndpointSettings{}
	}
	networking := &network.NetworkingConfig{EndpointsConfig: nets}

	for {
		resp, err := g.ContainerCreate(ctx, name, inspect, networking)
		if err != nil {
			return fmt.Errorf("ContainerCreate: %w", err)
		}
		if _, err := g.DockerCLIClient.Client().ContainerStart(ctx, resp.ID, client.ContainerStartOptions{}); err != nil {
			if strings.Contains(err.Error(), "no matching entries in passwd file") {
				_ = g.ContainerRemove(ctx, name)
				inspect.Config.User = ""
				continue
			}
			return fmt.Errorf("ContainerStart() error: %w", err)
		}
		break
	}
	return nil
}

func (g *Guard) ImageCreateTimeAndRepoTag(ctx context.Context, c container.InspectResponse) (time.Time, string, error) {
	img, err := g.DockerCLIClient.Client().ImageInspect(ctx, c.Image)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("ImageInspect: %w", err)
	}
	created, err := time.Parse(time.RFC3339, img.Created)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("parse image created time %q: %w", img.Created, err)
	}
	repoTag := ""
	if c.Config != nil {
		repoTag = c.Config.Image
	}
	if repoTag == "" && len(img.RepoTags) > 0 {
		repoTag = img.RepoTags[0]
	}
	log.WithCtx(ctx).Debugf("ImageCreateTimeAndRepoTag: %s, %s", created, repoTag)
	return created, repoTag, nil
}

func (g *Guard) ListRegistryMirrors(ctx context.Context) ([]string, error) {
	info, err := g.DockerCLIClient.Client().Info(ctx, client.InfoOptions{})
	if err != nil {
		return nil, fmt.Errorf("Client().Info: %w", err)
	}
	return info.Info.RegistryConfig.Mirrors, nil
}

func (g *Guard) RegistryMirrorInspect(c *containerInfo) error {
	refMap := make(map[string]struct{})
	var refs []name.Reference
	var errs []error

	if ref, err := newRef("", c.CurrentImage.Repository); err == nil && ref.Context().RegistryStr() != "index.docker.io" {
		refMap[ref.Name()] = struct{}{}
		refs = append(refs, ref)
	}

	for _, mirror := range c.RegistryMirrors {
		log.WithCtx(context.Background()).Infow("RegistryMirrorInspect", "container", c.Name, "registryMirror", strings.TrimSuffix(mirror, "/"))
		ref, err := newRef(mirror, c.CurrentImage.Repository)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, ok := refMap[ref.Name()]; !ok {
			refMap[ref.Name()] = struct{}{}
			refs = append(refs, ref)
		}
	}

	for _, ref := range refs {
		img, err := remote.Image(ref, remote.WithAuthFromKeychain(authn.DefaultKeychain), remote.WithTransport(defaultTransport))
		if err != nil {
			log.WithCtx(context.Background()).Errorw("getRemoteImage", "err", err)
			errs = append(errs, err)
			continue
		}
		file, err := img.ConfigFile()
		if err != nil {
			log.WithCtx(context.Background()).Error(err)
			errs = append(errs, err)
			continue
		}
		id, _ := img.ConfigName()
		c.RemoteImages = append(c.RemoteImages, &imageInfo{
			ImageCreate: file.Created.Time,
			Repository:  ref.String(),
			Reference:   ref,
			ImageID:     id.String(),
		})
		log.WithCtx(context.Background()).Infow("RegistryMirrorInspect", "container", c.Name, "ref", ref.Context(), "image", ref.String())
	}
	if len(errs) > 0 && len(c.RemoteImages) == 0 {
		return errors.Join(errs...)
	}
	return nil
}

func newRef(mirror, repoTag string) (name.Reference, error) {
	ref, err := name.ParseReference(repoTag)
	if err != nil {
		return nil, fmt.Errorf("name.ParseReference(%q): %w", repoTag, err)
	}
	// 非 docker hub 镜像不走 mirror；没有 mirror 时原样返回
	if ref.Context().RegistryStr() != "index.docker.io" || mirror == "" {
		return ref, nil
	}
	// 不带 scheme 的 mirror 地址按 https 处理
	if !strings.Contains(mirror, "://") {
		mirror = "https://" + mirror
	}
	u, err := url.Parse(mirror)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: %q", ErrInvalidRegistryMirror, mirror)
	}
	if u.Scheme == "http" {
		tag, err := name.NewTag(fmt.Sprintf("%s/%s", u.Host, repoTag), name.Insecure)
		if err != nil {
			return nil, fmt.Errorf("name.NewTag: %w", err)
		}
		return tag, nil
	}
	tag, err := name.NewTag(fmt.Sprintf("%s/%s", u.Host, repoTag))
	if err != nil {
		return nil, fmt.Errorf("name.NewTag: %w", err)
	}
	return tag, nil
}
