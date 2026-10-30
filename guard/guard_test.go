package guard

import (
	"context"
	"testing"
	"time"
)

// TestNewRef 覆盖 daemon.json 中 registry-mirrors 的各种取值场景。
// 例: "registry-mirrors": ["http://192.168.111.10:50000"],
// 原镜像 emqx/emqx:latest 必须解析成 192.168.111.10:50000/emqx/emqx:latest,
// 而不会出现 0.0.0.0:50000 之类的占位地址。
func TestNewRef(t *testing.T) {
	tests := []struct {
		name       string
		mirror     string
		repoTag    string
		wantRef    string
		wantScheme string
	}{
		{
			name:       "http mirror with port, docker hub image",
			mirror:     "http://192.168.111.10:50000",
			repoTag:    "emqx/emqx:latest",
			wantRef:    "192.168.111.10:50000/emqx/emqx:latest",
			wantScheme: "http",
		},
		{
			name:       "https mirror without port",
			mirror:     "https://mirror.example.com",
			repoTag:    "ubuntu:22.04",
			wantRef:    "mirror.example.com/ubuntu:22.04",
			wantScheme: "https",
		},
		{
			name:       "bare host mirror defaults to https",
			mirror:     "mirror.example.com",
			repoTag:    "nginx:1.25",
			wantRef:    "mirror.example.com/nginx:1.25",
			wantScheme: "https",
		},
		{
			// go-containerregistry 对 IP 地址 registry 自动按 http 处理
			name:       "bare IP host with port mirror",
			mirror:     "192.168.111.10:50000",
			repoTag:    "emqx/emqx:latest",
			wantRef:    "192.168.111.10:50000/emqx/emqx:latest",
			wantScheme: "http",
		},
		{
			name:       "loopback mirror keeps host as-is",
			mirror:     "http://0.0.0.0:50000",
			repoTag:    "whyour/qinglong:latest",
			wantRef:    "0.0.0.0:50000/whyour/qinglong:latest",
			wantScheme: "http",
		},
		{
			name:       "custom registry ignores mirror",
			mirror:     "http://192.168.111.10:50000",
			repoTag:    "lscr.io/linuxserver/transmission:latest",
			wantRef:    "lscr.io/linuxserver/transmission:latest",
			wantScheme: "https",
		},
		{
			name:       "no mirror keeps docker hub ref",
			mirror:     "",
			repoTag:    "emqx/emqx:latest",
			wantRef:    "index.docker.io/emqx/emqx:latest",
			wantScheme: "https",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref, err := newRef(tt.mirror, tt.repoTag)
			if err != nil {
				t.Fatalf("newRef(%q, %q) error: %v", tt.mirror, tt.repoTag, err)
			}
			if got := ref.Name(); got != tt.wantRef {
				t.Errorf("ref.Name() = %q, want %q", got, tt.wantRef)
			}
			if got := ref.Context().Scheme(); got != tt.wantScheme {
				t.Errorf("scheme = %q, want %q", got, tt.wantScheme)
			}
		})
	}
}

// TestNewRefInvalid 非法镜像地址必须报错
func TestNewRefInvalid(t *testing.T) {
	for _, mirror := range []string{"://bad", "http://:80"} {
		if _, err := newRef(mirror, "emqx/emqx:latest"); err == nil {
			t.Errorf("newRef(%q) expected error, got nil", mirror)
		}
	}
	if _, err := newRef("", ""); err == nil {
		t.Error("newRef with empty repoTag expected error, got nil")
	}
}

func TestPickUpdates(t *testing.T) {
	ctx := context.Background()
	base := time.Now().Add(-2 * time.Hour)
	mid := time.Now().Add(-1 * time.Hour)
	newest := time.Now()

	t.Run("stale mirror with same ID must not hide a newer mirror", func(t *testing.T) {
		info := &containerInfo{
			Name:         "emqx",
			CurrentImage: &imageInfo{Repository: "emqx/emqx:latest", ImageCreate: base, ImageID: "sha256:aaaa"},
			RemoteImages: []*imageInfo{
				// 第一个 mirror 缓存的是旧镜像(与本地同 ID),不能因此跳过后续 mirror
				{Repository: "192.168.110.69:80/emqx/emqx:latest", ImageCreate: base, ImageID: "sha256:aaaa"},
				{Repository: "192.168.111.10:50000/emqx/emqx:latest", ImageCreate: mid, ImageID: "sha256:bbbb"},
			},
		}
		got := pickUpdates(ctx, []*containerInfo{info})
		if len(got) != 1 {
			t.Fatalf("expected 1 update, got %d", len(got))
		}
		task := got["emqx"]
		if task == nil || task.Image.ImageID != "sha256:bbbb" {
			t.Fatalf("expected the newer mirror image, got %+v", task)
		}
		// 更新后的镜像名必须带 mirror registry 前缀
		if task.Image.Repository != "192.168.111.10:50000/emqx/emqx:latest" {
			t.Errorf("repository = %q, want %q", task.Image.Repository, "192.168.111.10:50000/emqx/emqx:latest")
		}
		// 容器最终镜像名保持原镜像名不变
		if task.FinalName != "emqx/emqx:latest" {
			t.Errorf("FinalName = %q, want emqx/emqx:latest", task.FinalName)
		}
	})

	t.Run("pull uses mirror ref, container keeps original name", func(t *testing.T) {
		// 模拟 RegistryMirrorInspect 产出的 remote image: Reference 即 pull 用的完整镜像名
		ref, err := newRef("http://192.168.111.10:50000", "emqx/emqx:latest")
		if err != nil {
			t.Fatal(err)
		}
		info := &containerInfo{
			Name:         "emqx",
			CurrentImage: &imageInfo{Repository: "emqx/emqx:latest", ImageCreate: base, ImageID: "sha256:aaaa"},
			RemoteImages: []*imageInfo{
				{Repository: ref.Name(), Reference: ref, ImageCreate: mid, ImageID: "sha256:bbbb"},
			},
		}
		got := pickUpdates(ctx, []*containerInfo{info})
		task := got["emqx"]
		if task == nil {
			t.Fatal("expected an update, got none")
		}
		// pull 用 mirror 前缀名
		if pullRef := task.Image.Reference.String(); pullRef != "192.168.111.10:50000/emqx/emqx:latest" {
			t.Fatalf("pullRef = %q, want 192.168.111.10:50000/emqx/emqx:latest", pullRef)
		}
		// 容器最终镜像名保持原镜像名
		if task.FinalName != "emqx/emqx:latest" {
			t.Fatalf("FinalName = %q, want emqx/emqx:latest", task.FinalName)
		}
	})

	t.Run("dangling image falls back to mirror name", func(t *testing.T) {
		ref, err := newRef("http://192.168.111.10:50000", "emqx/emqx:latest")
		if err != nil {
			t.Fatal(err)
		}
		info := &containerInfo{
			Name:         "emqx",
			CurrentImage: &imageInfo{Repository: "", ImageCreate: base, ImageID: "sha256:aaaa"},
			RemoteImages: []*imageInfo{
				{Repository: ref.Name(), Reference: ref, ImageCreate: mid, ImageID: "sha256:bbbb"},
			},
		}
		got := pickUpdates(ctx, []*containerInfo{info})
		if task := got["emqx"]; task == nil || task.FinalName != "192.168.111.10:50000/emqx/emqx:latest" {
			t.Fatalf("expected mirror name fallback, got %+v", task)
		}
	})

	t.Run("container already on mirror-prefixed name keeps it", func(t *testing.T) {
		ref, err := newRef("http://192.168.111.10:50000", "emqx/emqx:latest")
		if err != nil {
			t.Fatal(err)
		}
		const prefixed = "192.168.111.10:50000/emqx/emqx:latest"
		info := &containerInfo{
			Name:         "emqx",
			CurrentImage: &imageInfo{Repository: prefixed, ImageCreate: base, ImageID: "sha256:aaaa"},
			RemoteImages: []*imageInfo{
				{Repository: prefixed, Reference: ref, ImageCreate: mid, ImageID: "sha256:bbbb"},
			},
		}
		got := pickUpdates(ctx, []*containerInfo{info})
		task := got["emqx"]
		if task == nil {
			t.Fatal("expected an update, got none")
		}
		// 原名已是 mirror 前缀名，更新后保持不变，无需重打 tag
		if task.FinalName != prefixed {
			t.Fatalf("FinalName = %q, want %q", task.FinalName, prefixed)
		}
		if task.Image.Reference.String() != task.FinalName {
			t.Fatalf("pullRef = %q != FinalName %q", task.Image.Reference.String(), task.FinalName)
		}
	})

	t.Run("pick the newest among multiple newer mirrors", func(t *testing.T) {
		info := &containerInfo{
			Name:         "emqx",
			CurrentImage: &imageInfo{Repository: "emqx/emqx:latest", ImageCreate: base, ImageID: "sha256:aaaa"},
			RemoteImages: []*imageInfo{
				{Repository: "192.168.111.10:50000/emqx/emqx:latest", ImageCreate: mid, ImageID: "sha256:bbbb"},
				{Repository: "192.168.110.69:80/emqx/emqx:latest", ImageCreate: newest, ImageID: "sha256:cccc"},
			},
		}
		got := pickUpdates(ctx, []*containerInfo{info})
		if task := got["emqx"]; task == nil || task.Image.ImageID != "sha256:cccc" {
			t.Fatalf("expected newest mirror image, got %+v", task)
		}
	})

	t.Run("no update when all mirrors are older", func(t *testing.T) {
		info := &containerInfo{
			Name:         "emqx",
			CurrentImage: &imageInfo{Repository: "emqx/emqx:latest", ImageCreate: newest, ImageID: "sha256:aaaa"},
			RemoteImages: []*imageInfo{
				{Repository: "192.168.111.10:50000/emqx/emqx:latest", ImageCreate: mid, ImageID: "sha256:bbbb"},
			},
		}
		if got := pickUpdates(ctx, []*containerInfo{info}); len(got) != 0 {
			t.Fatalf("expected no update, got %+v", got)
		}
	})

	t.Run("no update when all mirrors serve the same image", func(t *testing.T) {
		info := &containerInfo{
			Name:         "emqx",
			CurrentImage: &imageInfo{Repository: "emqx/emqx:latest", ImageCreate: base, ImageID: "sha256:aaaa"},
			RemoteImages: []*imageInfo{
				{Repository: "192.168.111.10:50000/emqx/emqx:latest", ImageCreate: base, ImageID: "sha256:aaaa"},
			},
		}
		if got := pickUpdates(ctx, []*containerInfo{info}); len(got) != 0 {
			t.Fatalf("expected no update, got %+v", got)
		}
	})
}
