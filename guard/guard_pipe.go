package guard

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/youcd/toolkit/log"
)

var (
	guard *Guard
	once  sync.Once
)

func Pipe(ctx context.Context, containers []string) {
	var err error
	once.Do(func() {
		guard, err = NewGuard(ctx, containers)
		if err != nil {
			panic(err)
		}
	})

	containerList := getContainerJSONByName(ctx, guard.containers...)
	if len(containerList) == 0 {
		log.WithCtx(ctx).Error("no containers found")
		return
	}

	var containerInfos []*containerInfo
	for _, c := range containerList {
		createTime, repoTag, err := guard.ImageCreateTimeAndRepoTag(ctx, c)
		if err != nil {
			log.WithCtx(ctx).Warnf("get image create time error: %v", err)
			continue
		}
		containerInfos = append(containerInfos, &containerInfo{
			Name: strings.TrimPrefix(c.Name, "/"),
			CurrentImage: &imageInfo{
				Repository:  repoTag,
				ImageCreate: createTime,
				ImageID:     c.Image,
			},
		})
	}

	mirrors, err := guard.ListRegistryMirrors(ctx)
	if err != nil {
		log.WithCtx(ctx).Errorf("get registry mirrors error: %v", err)
		return
	}
	for _, info := range containerInfos {
		info.RegistryMirrors = append(info.RegistryMirrors, mirrors...)
	}

	for _, info := range containerInfos {
		if err := guard.RegistryMirrorInspect(info); err != nil {
			log.WithCtx(ctx).Debugf("registry inspect error: %v", err)
		}
	}

	updateMap := make(map[string]*imageInfo)
	for _, info := range containerInfos {
		for _, img := range info.RemoteImages {
			if info.CurrentImage.ImageID == img.ImageID {
				log.WithCtx(ctx).Infow("checkImageID", "container", info.Name, "ImageID", img.ImageID)
				break
			}
			if img.ImageCreate.After(info.CurrentImage.ImageCreate) {
				if curr, exists := updateMap[info.Name]; !exists || img.ImageCreate.After(curr.ImageCreate) {
					updateMap[info.Name] = img
					log.WithCtx(ctx).Debugf("found newer image: %s -> %s", info.Name, img.Repository)
				}
				break
			}
		}
	}

	var wg sync.WaitGroup
	for name, img := range updateMap {
		wg.Add(1)
		go func(name string, img *imageInfo) {
			defer wg.Done()

			// Preserve the full image name including registry prefix
			newImage := img.Reference.String()
			location := time.Now().Location()
			log.WithCtx(ctx).Infof("updating container: %s to release time: %s, image: %s", name, img.ImageCreate.In(location).Format(time.DateTime), newImage)
			if err := guard.ImagePull(ctx, img.Reference.String(), func(_ string) string { return newImage }); err != nil {
				log.WithCtx(ctx).Errorf("pull image error: %v", err)
				return
			}
			if err := guard.UpdateContainerImage(ctx, name, newImage); err != nil {
				log.WithCtx(ctx).Errorf("update container error: %v", err)
			}
		}(name, img)
	}
	wg.Wait()

	// todo: clean up unused images
}

func getContainerJSONByName(ctx context.Context, names ...string) []container.InspectResponse {
	var list []container.InspectResponse
	for _, name := range names {
		inspect, err := guard.DockerCLIClient.Client().ContainerInspect(ctx, name, client.ContainerInspectOptions{})
		if err != nil {
			log.WithCtx(ctx).Error(err)
			continue
		}
		list = append(list, inspect.Container)
	}
	return list
}
