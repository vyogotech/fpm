package ociregistry

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fpm/internal/config"
	"fpm/internal/metadata"
	"fpm/internal/wheels"

	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/memory"
)

// ImageLayoutExpandedV1 identifies the filesystem layout inside the companion
// expanded OCI container image (<repo>/images/<org>/<app>:<version>).
const ImageLayoutExpandedV1 = "expanded-v1"

// PushExpandedImage unpacks the .fpm archive into a standard OCI container image
// (app layer + unpacked site-packages layer from any vendored wheels) and pushes
// it to <repo>/images/<org>/<app>:<version> so Kubernetes OCI Image Volumes and
// container runtimes can mount the expanded app directly without affecting existing
// .fpm artifact consumers.
func PushExpandedImage(ctx context.Context, repoConfig config.RepositoryConfig, fpmFilePath string, appMeta *metadata.AppMetadata, extraTags []string) (ocispec.Descriptor, string, error) {
	if appMeta == nil {
		return ocispec.Descriptor{}, "", fmt.Errorf("app metadata is required for expanded image push")
	}
	if appMeta.Org == "" || appMeta.AppName == "" || appMeta.PackageVersion == "" {
		return ocispec.Descriptor{}, "", fmt.Errorf("org, app name and package version are required for expanded image push")
	}

	imageRepoPath, err := ResolveImageRepoPath(repoConfig.URL, appMeta.Org, appMeta.AppName)
	if err != nil {
		return ocispec.Descriptor{}, "", err
	}
	imageRepo, err := NewImageRepository(repoConfig, appMeta.Org, appMeta.AppName)
	if err != nil {
		return ocispec.Descriptor{}, "", err
	}

	memStore := memory.New()
	manifestDesc, err := buildExpandedImageInStore(ctx, memStore, fpmFilePath, appMeta)
	if err != nil {
		return ocispec.Descriptor{}, "", err
	}

	primaryTag := appMeta.PackageVersion
	if err := memStore.Tag(ctx, manifestDesc, primaryTag); err != nil {
		return ocispec.Descriptor{}, "", fmt.Errorf("failed to tag expanded image manifest with %s: %w", primaryTag, err)
	}
	for _, tag := range extraTags {
		if tag != "" && tag != primaryTag {
			if err := memStore.Tag(ctx, manifestDesc, tag); err != nil {
				return ocispec.Descriptor{}, "", fmt.Errorf("failed to tag expanded image manifest with %s: %w", tag, err)
			}
		}
	}

	copyOpts := oras.DefaultCopyOptions
	if _, err := oras.Copy(ctx, memStore, primaryTag, imageRepo, primaryTag, copyOpts); err != nil {
		return ocispec.Descriptor{}, "", fmt.Errorf("failed to push expanded OCI image to %s: %w", imageRepo.Reference.String(), err)
	}
	for _, tag := range extraTags {
		if tag != "" && tag != primaryTag {
			if _, err := oras.Copy(ctx, memStore, tag, imageRepo, tag, copyOpts); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to push expanded OCI image extra tag %s: %v\n", tag, err)
			}
		}
	}

	return manifestDesc, imageRepoPath + ":" + primaryTag, nil
}

func buildExpandedImageInStore(ctx context.Context, store *memory.Store, fpmFilePath string, appMeta *metadata.AppMetadata) (ocispec.Descriptor, error) {
	checksumHex, err := fileSHA256Hex(fpmFilePath)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to hash package file %s: %w", fpmFilePath, err)
	}

	zr, err := zip.OpenReader(fpmFilePath)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to open .fpm archive %s: %w", fpmFilePath, err)
	}
	defer zr.Close()

	var layers []ocispec.Descriptor
	var diffIDs []digest.Digest

	// Layer 1: unpacked app tree (app source, compiled assets, metadata, icon, wheels/fpm-lock.txt; omits *.whl).
	appLayerBytes, appDiffID, err := buildAppTarGzipLayer(&zr.Reader)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to build app OCI layer: %w", err)
	}
	appLayerDesc, err := oras.PushBytes(ctx, store, ocispec.MediaTypeImageLayerGzip, appLayerBytes)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to stage app OCI layer: %w", err)
	}
	layers = append(layers, appLayerDesc)
	diffIDs = append(diffIDs, appDiffID)

	// Layer 2: unpacked Python wheels under site-packages/ (when the .fpm carries vendored wheels).
	spLayerBytes, spDiffID, hasSitePackages, err := buildSitePackagesTarGzipLayer(&zr.Reader)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to build site-packages OCI layer: %w", err)
	}
	if hasSitePackages {
		spLayerDesc, err := oras.PushBytes(ctx, store, ocispec.MediaTypeImageLayerGzip, spLayerBytes)
		if err != nil {
			return ocispec.Descriptor{}, fmt.Errorf("failed to stage site-packages OCI layer: %w", err)
		}
		layers = append(layers, spLayerDesc)
		diffIDs = append(diffIDs, spDiffID)
	}

	now := time.Now().UTC()
	labels := map[string]string{
		AnnotationOrg:         appMeta.Org,
		AnnotationAppName:     appMeta.AppName,
		AnnotationVersion:     appMeta.PackageVersion,
		AnnotationPackageType: appMeta.PackageType,
		AnnotationImageLayout: ImageLayoutExpandedV1,
	}
	if appMeta.WheelPlatform != "" {
		labels[AnnotationWheelPlatform] = appMeta.WheelPlatform
	}
	if appMeta.WheelPythonVersion != "" {
		labels[AnnotationWheelPythonVersion] = appMeta.WheelPythonVersion
	}

	imgConfig := ocispec.Image{
		Created: &now,
		Platform: ocispec.Platform{
			OS:           "linux",
			Architecture: imageArchFromWheelPlatform(appMeta.WheelPlatform),
		},
		Config: ocispec.ImageConfig{
			Labels: labels,
		},
		RootFS: ocispec.RootFS{
			Type:    "layers",
			DiffIDs: diffIDs,
		},
	}
	configBytes, err := json.Marshal(imgConfig)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to marshal OCI image config: %w", err)
	}
	configDesc, err := oras.PushBytes(ctx, store, ocispec.MediaTypeImageConfig, configBytes)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to stage OCI image config: %w", err)
	}

	annotations := buildAnnotations(appMeta, filepath.Base(fpmFilePath), checksumHex)
	annotations[AnnotationImageLayout] = ImageLayoutExpandedV1

	// Standard OCI Image Manifest (empty ArtifactType) so containerd / kubelet
	// OCI Image Volume mounts accept the image without artifact-type rejections.
	manifest := ocispec.Manifest{
		Versioned:   specs.Versioned{SchemaVersion: 2},
		MediaType:   ocispec.MediaTypeImageManifest,
		Config:      configDesc,
		Layers:      layers,
		Annotations: annotations,
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to marshal OCI image manifest: %w", err)
	}
	manifestDesc, err := oras.PushBytes(ctx, store, ocispec.MediaTypeImageManifest, manifestBytes)
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("failed to stage OCI image manifest: %w", err)
	}
	return manifestDesc, nil
}

func buildAppTarGzipLayer(zr *zip.Reader) ([]byte, digest.Digest, error) {
	files := make([]*zip.File, len(zr.File))
	copy(files, zr.File)
	sort.Slice(files, func(i, j int) bool {
		return files[i].Name < files[j].Name
	})

	var gzBuf bytes.Buffer
	gzWriter, err := gzip.NewWriterLevel(&gzBuf, gzip.DefaultCompression)
	if err != nil {
		return nil, "", err
	}
	gzWriter.ModTime = time.Unix(0, 0).UTC()

	diffHasher := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(gzWriter, diffHasher))

	seen := map[string]bool{}
	wheelsPrefix := wheels.DirName + "/"

	for _, f := range files {
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		clean, ok := sanitizeArchivePath(f.Name)
		if !ok {
			if isUnsafeArchivePath(f.Name) {
				return nil, "", fmt.Errorf("unsafe path in archive: %q", f.Name)
			}
			continue
		}
		if strings.HasPrefix(clean, wheelsPrefix) && strings.HasSuffix(clean, ".whl") {
			continue
		}
		if f.FileInfo().IsDir() {
			if err := ensureDir(tw, seen, clean); err != nil {
				return nil, "", err
			}
			continue
		}
		if seen[clean] {
			continue
		}
		if err := ensureParentDirs(tw, seen, clean); err != nil {
			return nil, "", err
		}
		mode := int64(0o644)
		if f.Mode()&0o111 != 0 {
			mode = 0o755
		}
		if err := writeZipFileToTar(tw, f, clean, mode); err != nil {
			return nil, "", err
		}
		seen[clean] = true
	}

	if err := tw.Close(); err != nil {
		return nil, "", err
	}
	if err := gzWriter.Close(); err != nil {
		return nil, "", err
	}
	return gzBuf.Bytes(), digest.NewDigestFromBytes(digest.SHA256, diffHasher.Sum(nil)), nil
}

func buildSitePackagesTarGzipLayer(zr *zip.Reader) ([]byte, digest.Digest, bool, error) {
	wheelsPrefix := wheels.DirName + "/"
	var whlFiles []*zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		clean, ok := sanitizeArchivePath(f.Name)
		if !ok {
			continue
		}
		if strings.HasPrefix(clean, wheelsPrefix) && strings.HasSuffix(clean, ".whl") {
			whlFiles = append(whlFiles, f)
		}
	}
	if len(whlFiles) == 0 {
		return nil, "", false, nil
	}

	sort.Slice(whlFiles, func(i, j int) bool {
		return whlFiles[i].Name < whlFiles[j].Name
	})

	var gzBuf bytes.Buffer
	gzWriter, err := gzip.NewWriterLevel(&gzBuf, gzip.DefaultCompression)
	if err != nil {
		return nil, "", false, err
	}
	gzWriter.ModTime = time.Unix(0, 0).UTC()

	diffHasher := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(gzWriter, diffHasher))

	seen := map[string]bool{}
	for _, wf := range whlFiles {
		rc, err := wf.Open()
		if err != nil {
			return nil, "", false, fmt.Errorf("failed to open wheel %s: %w", wf.Name, err)
		}
		whlBytes, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil {
			return nil, "", false, fmt.Errorf("failed to read wheel %s: %w", wf.Name, readErr)
		}

		wzr, err := zip.NewReader(bytes.NewReader(whlBytes), int64(len(whlBytes)))
		if err != nil {
			return nil, "", false, fmt.Errorf("failed to open wheel zip %s: %w", wf.Name, err)
		}

		entries := make([]*zip.File, len(wzr.File))
		copy(entries, wzr.File)
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name < entries[j].Name
		})

		for _, entry := range entries {
			if entry.FileInfo().IsDir() || entry.Mode()&os.ModeSymlink != 0 {
				continue
			}
			clean, ok := sanitizeArchivePath(entry.Name)
			if !ok {
				if isUnsafeArchivePath(entry.Name) {
					return nil, "", false, fmt.Errorf("unsafe path in wheel %s: %q", wf.Name, entry.Name)
				}
				continue
			}
			destPath, isScript, mapped := mapWheelEntryPath(clean)
			if !mapped || seen[destPath] {
				continue
			}
			if err := ensureParentDirs(tw, seen, destPath); err != nil {
				return nil, "", false, err
			}
			mode := int64(0o644)
			if isScript || entry.Mode()&0o111 != 0 {
				mode = 0o755
			}
			if err := writeZipFileToTar(tw, entry, destPath, mode); err != nil {
				return nil, "", false, err
			}
			seen[destPath] = true
		}
	}

	if err := tw.Close(); err != nil {
		return nil, "", false, err
	}
	if err := gzWriter.Close(); err != nil {
		return nil, "", false, err
	}
	return gzBuf.Bytes(), digest.NewDigestFromBytes(digest.SHA256, diffHasher.Sum(nil)), true, nil
}

// mapWheelEntryPath translates PEP 427 wheel paths into site-packages/ paths so
// unpacked wheels can be imported directly via PYTHONPATH without pip install.
func mapWheelEntryPath(clean string) (destPath string, isScript bool, ok bool) {
	parts := strings.Split(clean, "/")
	if len(parts) >= 3 && strings.HasSuffix(parts[0], ".data") {
		rest := path.Join(parts[2:]...)
		switch parts[1] {
		case "purelib", "platlib":
			return "site-packages/" + rest, false, true
		case "scripts":
			return "site-packages/bin/" + rest, true, true
		default:
			return "site-packages/" + clean, false, true
		}
	}
	if len(parts) == 2 && strings.HasSuffix(parts[0], ".data") {
		return "", false, false
	}
	return "site-packages/" + clean, false, true
}

func sanitizeArchivePath(raw string) (string, bool) {
	s := strings.ReplaceAll(raw, "\\", "/")
	s = strings.TrimLeft(s, "/")
	if s == "" {
		return "", false
	}
	clean := path.Clean(s)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", false
	}
	return clean, true
}

func isUnsafeArchivePath(raw string) bool {
	s := strings.ReplaceAll(raw, "\\", "/")
	s = strings.TrimLeft(s, "/")
	if s == "" {
		return false
	}
	clean := path.Clean(s)
	return clean == ".." || strings.HasPrefix(clean, "../")
}

func ensureParentDirs(tw *tar.Writer, seen map[string]bool, filePath string) error {
	dir := path.Dir(filePath)
	if dir == "." || dir == "" {
		return nil
	}
	return ensureDir(tw, seen, dir)
}

func ensureDir(tw *tar.Writer, seen map[string]bool, dirPath string) error {
	if dirPath == "." || dirPath == "" {
		return nil
	}
	parts := strings.Split(dirPath, "/")
	cur := ""
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur = cur + "/" + p
		}
		if seen[cur] {
			continue
		}
		hdr := &tar.Header{
			Typeflag: tar.TypeDir,
			Name:     cur + "/",
			Mode:     0o755,
			Uid:      0,
			Gid:      0,
			ModTime:  time.Unix(0, 0).UTC(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		seen[cur] = true
	}
	return nil
}

func writeZipFileToTar(tw *tar.Writer, f *zip.File, destName string, mode int64) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	data, err := io.ReadAll(rc)
	if err != nil {
		return err
	}

	hdr := &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     destName,
		Size:     int64(len(data)),
		Mode:     mode,
		Uid:      0,
		Gid:      0,
		ModTime:  time.Unix(0, 0).UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = tw.Write(data)
	return err
}

func fileSHA256Hex(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func imageArchFromWheelPlatform(wheelPlatform string) string {
	lower := strings.ToLower(wheelPlatform)
	if strings.Contains(lower, "aarch64") || strings.Contains(lower, "arm64") {
		return "arm64"
	}
	return "amd64"
}
