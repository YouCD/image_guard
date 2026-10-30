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
	guard   *Guard
	guardMu sync.Mutex
)

func Pipe(ctx context.Context, containers []string) {
	// 锁住整个流程，避免并发执行时重复更新同一容器
	guardMu.Lock()
	defer guardMu.Unlock()

	// 懒加载初始化，失败不 panic，下次调度重试
	if guard == nil {
		g, err := NewGuard(ctx, containers)
		if err != nil {
			log.WithCtx(ctx).Errorf("init guard error: %v", err)
			return
		}
		guard = g
	}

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

	updateMap := pickUpdates(ctx, containerInfos)

	var wg sync.WaitGroup
	for name, task := range updateMap {
		wg.Add(1)
		go func(name string, task *updateTask) {
			defer wg.Done()

			img := task.Image
			pullRef := img.Repository
			if img.Reference != nil {
				pullRef = img.Reference.String()
			}
			location := time.Now().Location()
			log.WithCtx(ctx).Infof("updating container: %s to release time: %s, image: %s", name, img.ImageCreate.In(location).Format(time.DateTime), task.FinalName)
			// 从 mirror 拉取后重打回原镜像名，容器镜像名保持不变
			var tagFunc func(string) string
			if task.FinalName != pullRef {
				tagFunc = func(string) string { return task.FinalName }
			}
			if err := guard.ImagePull(ctx, pullRef, tagFunc); err != nil {
				log.WithCtx(ctx).Errorf("pull image error: %v", err)
				return
			}
			if err := guard.UpdateContainerImage(ctx, name, task.FinalName); err != nil {
				log.WithCtx(ctx).Errorf("update container error: %v", err)
			}
		}(name, task)
	}
	wg.Wait()

	// todo: clean up unused images
}

// updateTask 是单个容器的更新计划
type updateTask struct {
	Image     *imageInfo // 从 mirror 检出的新镜像，用其 Reference 拉取
	FinalName string     // 容器最终使用的镜像名，保持原镜像名不变
}

// pickUpdates 从各 mirror 的远程镜像中为每个容器挑选更新时间最新的镜像。
// 返回容器名 -> 更新计划的映射；已是最新或全部更旧的容器不在结果中。
func pickUpdates(ctx context.Context, infos []*containerInfo) map[string]*updateTask {
	updateMap := make(map[string]*updateTask)
	for _, info := range infos {
		for _, img := range info.RemoteImages {
			if info.CurrentImage.ImageID == img.ImageID {
				log.WithCtx(ctx).Infow("checkImageID", "container", info.Name, "ImageID", img.ImageID)
				continue
			}
			if !img.ImageCreate.After(info.CurrentImage.ImageCreate) {
				continue
			}
			if curr, exists := updateMap[info.Name]; !exists || img.ImageCreate.After(curr.Image.ImageCreate) {
				// 容器最终仍使用原镜像名，mirror 地址只用于拉取
				finalName := img.Repository
				if img.Reference != nil {
					finalName = img.Reference.String()
				}
				if info.CurrentImage.Repository != "" {
					finalName = info.CurrentImage.Repository
				}
				updateMap[info.Name] = &updateTask{Image: img, FinalName: finalName}
				log.WithCtx(ctx).Debugf("found newer image: %s -> %s", info.Name, img.Repository)
			}
		}
	}
	return updateMap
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
