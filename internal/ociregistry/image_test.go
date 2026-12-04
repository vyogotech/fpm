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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"fpm/internal/config"
	"fpm/internal/metadata"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2/content/memory"
)

func TestResolveImageRepoPath(t *testing.T) {
	tests := []struct {
		name     string
		baseURL  string
		org      string
		app      string
		expected string
	}{
		{
			name:     "GHCR standard path",
			baseURL:  "ghcr.io/vyogotech/fpm",
			org:      "frappe",
			app:      "erpnext",
			expected: "ghcr.io/vyogotech/fpm/images/frappe/erpnext",
		},
		{
			name:     "Localhost bare host adds fpm/images prefix",
			baseURL:  "localhost:5000",
			org:      "myorg",
			app:      "custom_app",
			expected: "localhost:5000/fpm/images/myorg/custom_app",
		},
		{
			name:     "HTTP prefix stripped",
			baseURL:  "http://127.0.0.1:5000/repo",
			org:      "testorg",
			app:      "testapp",
			expected: "127.0.0.1:5000/repo/images/testorg/testapp",
		},
		{
			name:     "HTTPS prefix stripped with trailing slash",
			baseURL:  "https://registry.example.com/v2/packages/",
			org:      "earthians",
			app:      "marley",
			expected: "registry.example.com/v2/packages/images/earthians/marley",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actual, err := ResolveImageRepoPath(tt.baseURL, tt.org, tt.app)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, actual)
		})
	}
}

func TestImageArchFromWheelPlatform(t *testing.T) {
	assert.Equal(t, "amd64", imageArchFromWheelPlatform(""))
	assert.Equal(t, "amd64", imageArchFromWheelPlatform("manylinux2014_x86_64"))
	assert.Equal(t, "arm64", imageArchFromWheelPlatform("manylinux_2_28_aarch64"))
	assert.Equal(t, "arm64", imageArchFromWheelPlatform("linux_arm64"))
}

func buildTestWheelBytes(t *testing.T, entries []struct {
	name string
	body string
	mode os.FileMode
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{
			Name:   e.name,
			Method: zip.Deflate,
		}
		if e.mode != 0 {
			hdr.SetMode(e.mode)
		} else {
			hdr.SetMode(0o644)
		}
		w, err := zw.CreateHeader(hdr)
		require.NoError(t, err)
		_, err = w.Write([]byte(e.body))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func writeTestFPMArchive(t *testing.T, path string, includeWheels bool) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	defer f.Close()

	zw := zip.NewWriter(f)
	addFile := func(name string, data []byte, mode os.FileMode) {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		require.NoError(t, err)
		_, err = w.Write(data)
		require.NoError(t, err)
	}

	addFile("crm/hooks.py", []byte("app_name = 'crm'\n"), 0o644)
	addFile("crm/public/frontend/index.html", []byte("<html>CRM</html>"), 0o644)
	addFile("app_metadata.json", []byte(`{"org":"frappe","app_name":"crm","package_version":"16.0.2"}`), 0o644)
	addFile("icon.svg", []byte("<svg/>"), 0o644)
	addFile("wheels/fpm-lock.txt", []byte("pkg-a==1.0.0\npkg-b==2.0.0\n"), 0o644)

	if includeWheels {
		whlA := buildTestWheelBytes(t, []struct {
			name string
			body string
			mode os.FileMode
		}{
			{name: "pkg_a/__init__.py", body: "VERSION = '1.0.0'\n", mode: 0o644},
			{name: "pkg_a-1.0.0.dist-info/METADATA", body: "Name: pkg-a\nVersion: 1.0.0\n", mode: 0o644},
			{name: "pkg_a-1.0.0.data/purelib/extra_mod/helper.py", body: "def hi(): return 'ok'\n", mode: 0o644},
			{name: "pkg_a-1.0.0.data/scripts/mytool", body: "#!/usr/bin/env python3\n", mode: 0o755},
		})
		addFile("wheels/pkg_a-1.0.0-py3-none-any.whl", whlA, 0o644)

		whlB := buildTestWheelBytes(t, []struct {
			name string
			body string
			mode os.FileMode
		}{
			{name: "pkg_b/__init__.py", body: "B = 2\n", mode: 0o644},
			{name: "pkg_b-2.0.0.data/platlib/pkg_b/native.so", body: "ELF", mode: 0o755},
			// Duplicate path across wheels must be deduplicated cleanly.
			{name: "pkg_a/__init__.py", body: "DUPLICATE\n", mode: 0o644},
		})
		addFile("wheels/pkg_b-2.0.0-cp314-cp314-manylinux_2_17_x86_64.whl", whlB, 0o644)
	}

	require.NoError(t, zw.Close())
}

type tarEntryInfo struct {
	typeflag byte
	mode     int64
	body     string
}

func readTarGzipLayer(t *testing.T, gzBytes []byte) (digest.Digest, map[string]tarEntryInfo) {
	t.Helper()
	gr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	require.NoError(t, err)
	defer gr.Close()

	rawTar, err := io.ReadAll(gr)
	require.NoError(t, err)

	sum := sha256.Sum256(rawTar)
	diffID := digest.NewDigestFromBytes(digest.SHA256, sum[:])

	tr := tar.NewReader(bytes.NewReader(rawTar))
	entries := map[string]tarEntryInfo{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		if _, dup := entries[hdr.Name]; dup {
			t.Fatalf("duplicate tar entry found: %s", hdr.Name)
		}
		var body string
		if hdr.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			require.NoError(t, err)
			body = string(b)
		}
		entries[hdr.Name] = tarEntryInfo{
			typeflag: hdr.Typeflag,
			mode:     hdr.Mode,
			body:     body,
		}
	}
	return diffID, entries
}

func TestBuildExpandedImageInStore_WithWheels(t *testing.T) {
	ctx := context.Background()
	fpmPath := filepath.Join(t.TempDir(), "crm-16.0.2.fpm")
	writeTestFPMArchive(t, fpmPath, true)

	appMeta := &metadata.AppMetadata{
		Org:                "frappe",
		AppName:            "crm",
		PackageVersion:     "16.0.2",
		Title:              "Frappe CRM",
		License:            "AGPLv3",
		Icon:               "/assets/crm/images/logo.svg",
		IconFile:           "icon.svg",
		PackageType:        "prod",
		WheelPlatform:      "manylinux2014_x86_64",
		WheelPythonVersion: "3.14",
	}

	store := memory.New()
	manifestDesc, err := buildExpandedImageInStore(ctx, store, fpmPath, appMeta)
	require.NoError(t, err)
	assert.Equal(t, ocispec.MediaTypeImageManifest, manifestDesc.MediaType)

	rc, err := store.Fetch(ctx, manifestDesc)
	require.NoError(t, err)
	defer rc.Close()

	var manifest ocispec.Manifest
	require.NoError(t, json.NewDecoder(rc).Decode(&manifest))

	assert.Equal(t, 2, manifest.SchemaVersion)
	assert.Equal(t, ocispec.MediaTypeImageManifest, manifest.MediaType)
	assert.Empty(t, manifest.ArtifactType)
	assert.Equal(t, ocispec.MediaTypeImageConfig, manifest.Config.MediaType)
	require.Len(t, manifest.Layers, 2)
	assert.Equal(t, ocispec.MediaTypeImageLayerGzip, manifest.Layers[0].MediaType)
	assert.Equal(t, ocispec.MediaTypeImageLayerGzip, manifest.Layers[1].MediaType)
	assert.Equal(t, ImageLayoutExpandedV1, manifest.Annotations[AnnotationImageLayout])
	assert.Equal(t, "Frappe CRM", manifest.Annotations[AnnotationAppTitle])
	assert.Equal(t, "AGPLv3", manifest.Annotations[AnnotationLicense])

	// Verify config & DiffIDs
	cfgRC, err := store.Fetch(ctx, manifest.Config)
	require.NoError(t, err)
	defer cfgRC.Close()

	var imgCfg ocispec.Image
	require.NoError(t, json.NewDecoder(cfgRC).Decode(&imgCfg))
	assert.Equal(t, "linux", imgCfg.OS)
	assert.Equal(t, "amd64", imgCfg.Architecture)
	assert.Equal(t, "layers", imgCfg.RootFS.Type)
	require.Len(t, imgCfg.RootFS.DiffIDs, 2)

	// Layer 1: App files (without *.whl)
	l1RC, err := store.Fetch(ctx, manifest.Layers[0])
	require.NoError(t, err)
	l1Bytes, err := io.ReadAll(l1RC)
	_ = l1RC.Close()
	require.NoError(t, err)

	l1DiffID, l1Entries := readTarGzipLayer(t, l1Bytes)
	assert.Equal(t, imgCfg.RootFS.DiffIDs[0], l1DiffID)
	assert.Contains(t, l1Entries, "crm/hooks.py")
	assert.Contains(t, l1Entries, "crm/public/frontend/index.html")
	assert.Contains(t, l1Entries, "app_metadata.json")
	assert.Contains(t, l1Entries, "icon.svg")
	assert.Contains(t, l1Entries, "wheels/fpm-lock.txt")
	assert.Equal(t, int64(0o755), l1Entries["crm/"].mode)
	assert.Equal(t, int64(0o644), l1Entries["crm/hooks.py"].mode)
	for name := range l1Entries {
		assert.False(t, strings.HasSuffix(name, ".whl"), "layer 1 must not contain wheel %s", name)
	}

	// Layer 2: Unpacked site-packages
	l2RC, err := store.Fetch(ctx, manifest.Layers[1])
	require.NoError(t, err)
	l2Bytes, err := io.ReadAll(l2RC)
	_ = l2RC.Close()
	require.NoError(t, err)

	l2DiffID, l2Entries := readTarGzipLayer(t, l2Bytes)
	assert.Equal(t, imgCfg.RootFS.DiffIDs[1], l2DiffID)
	assert.Contains(t, l2Entries, "site-packages/")
	assert.Equal(t, "VERSION = '1.0.0'\n", l2Entries["site-packages/pkg_a/__init__.py"].body)
	assert.Contains(t, l2Entries, "site-packages/pkg_a-1.0.0.dist-info/METADATA")
	assert.Contains(t, l2Entries, "site-packages/extra_mod/helper.py")
	assert.Contains(t, l2Entries, "site-packages/bin/mytool")
	assert.Equal(t, int64(0o755), l2Entries["site-packages/bin/mytool"].mode)
	assert.Contains(t, l2Entries, "site-packages/pkg_b/__init__.py")
	assert.Contains(t, l2Entries, "site-packages/pkg_b/native.so")
	assert.Equal(t, int64(0o755), l2Entries["site-packages/pkg_b/native.so"].mode)
}

func TestBuildExpandedImageInStore_NoWheels(t *testing.T) {
	ctx := context.Background()
	fpmPath := filepath.Join(t.TempDir(), "crm-16.0.2.fpm")
	writeTestFPMArchive(t, fpmPath, false)

	appMeta := &metadata.AppMetadata{
		Org:            "frappe",
		AppName:        "crm",
		PackageVersion: "16.0.2",
		PackageType:    "prod",
		WheelPlatform:  "manylinux_2_28_aarch64",
	}

	store := memory.New()
	manifestDesc, err := buildExpandedImageInStore(ctx, store, fpmPath, appMeta)
	require.NoError(t, err)

	rc, err := store.Fetch(ctx, manifestDesc)
	require.NoError(t, err)
	defer rc.Close()

	var manifest ocispec.Manifest
	require.NoError(t, json.NewDecoder(rc).Decode(&manifest))
	require.Len(t, manifest.Layers, 1)

	cfgRC, err := store.Fetch(ctx, manifest.Config)
	require.NoError(t, err)
	defer cfgRC.Close()

	var imgCfg ocispec.Image
	require.NoError(t, json.NewDecoder(cfgRC).Decode(&imgCfg))
	assert.Equal(t, "arm64", imgCfg.Architecture)
	require.Len(t, imgCfg.RootFS.DiffIDs, 1)

	l1RC, err := store.Fetch(ctx, manifest.Layers[0])
	require.NoError(t, err)
	l1Bytes, err := io.ReadAll(l1RC)
	_ = l1RC.Close()
	require.NoError(t, err)

	l1DiffID, _ := readTarGzipLayer(t, l1Bytes)
	assert.Equal(t, imgCfg.RootFS.DiffIDs[0], l1DiffID)
}

type mockOCIManifestEntry struct {
	mediaType string
	body      []byte
	digest    string
}

func newMockOCIRegistryServer(t *testing.T) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	blobs := map[string][]byte{}
	uploads := map[string]*bytes.Buffer{}
	manifests := map[string]mockOCIManifestEntry{}
	uploadSeq := 0

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}

		// Blob upload initiation: POST /v2/<repo>/blobs/uploads/
		if strings.HasSuffix(p, "/blobs/uploads/") && r.Method == http.MethodPost {
			mu.Lock()
			uploadSeq++
			uid := fmt.Sprintf("u%d", uploadSeq)
			uploads[uid] = &bytes.Buffer{}
			mu.Unlock()

			repoPart := strings.TrimSuffix(p, "/blobs/uploads/")
			if d := r.URL.Query().Get("digest"); d != "" {
				data, _ := io.ReadAll(r.Body)
				mu.Lock()
				blobs[d] = data
				mu.Unlock()
				w.Header().Set("Docker-Content-Digest", d)
				w.WriteHeader(http.StatusCreated)
				return
			}
			w.Header().Set("Location", repoPart+"/blobs/uploads/"+uid)
			w.Header().Set("Docker-Upload-UUID", uid)
			w.WriteHeader(http.StatusAccepted)
			return
		}

		// Chunk / finalize upload: PATCH or PUT /v2/<repo>/blobs/uploads/<uid>
		if idx := strings.Index(p, "/blobs/uploads/"); idx >= 0 {
			uid := p[idx+len("/blobs/uploads/"):]
			body, _ := io.ReadAll(r.Body)

			mu.Lock()
			buf, ok := uploads[uid]
			if !ok {
				mu.Unlock()
				w.WriteHeader(http.StatusNotFound)
				return
			}
			buf.Write(body)
			curLen := buf.Len()
			if r.Method == http.MethodPatch {
				mu.Unlock()
				w.Header().Set("Location", p)
				w.Header().Set("Range", fmt.Sprintf("0-%d", curLen-1))
				w.WriteHeader(http.StatusAccepted)
				return
			}
			if r.Method == http.MethodPut {
				d := r.URL.Query().Get("digest")
				blobs[d] = append([]byte(nil), buf.Bytes()...)
				delete(uploads, uid)
				mu.Unlock()
				w.Header().Set("Docker-Content-Digest", d)
				w.WriteHeader(http.StatusCreated)
				return
			}
			mu.Unlock()
		}

		// Blobs GET / HEAD: /v2/<repo>/blobs/<digest>
		if idx := strings.Index(p, "/blobs/"); idx >= 0 {
			dgst := p[idx+len("/blobs/"):]
			mu.Lock()
			data, ok := blobs[dgst]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
			w.Header().Set("Docker-Content-Digest", dgst)
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(data)
			}
			return
		}

		// Manifests PUT / GET / HEAD: /v2/<repo>/manifests/<ref>
		if idx := strings.Index(p, "/manifests/"); idx >= 0 {
			repoName := strings.TrimPrefix(p[:idx], "/v2/")
			ref := p[idx+len("/manifests/"):]
			key := repoName + "@" + ref

			if r.Method == http.MethodPut {
				body, _ := io.ReadAll(r.Body)
				sum := sha256.Sum256(body)
				dgst := "sha256:" + hex.EncodeToString(sum[:])
				ct := r.Header.Get("Content-Type")
				entry := mockOCIManifestEntry{mediaType: ct, body: body, digest: dgst}
				mu.Lock()
				manifests[key] = entry
				manifests[repoName+"@"+dgst] = entry
				mu.Unlock()
				w.Header().Set("Docker-Content-Digest", dgst)
				w.WriteHeader(http.StatusCreated)
				return
			}

			mu.Lock()
			entry, ok := manifests[key]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", entry.mediaType)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(entry.body)))
			w.Header().Set("Docker-Content-Digest", entry.digest)
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(entry.body)
			}
			return
		}

		w.WriteHeader(http.StatusNotFound)
	}))
}

func TestPushAndPushExpandedImage_MockRegistry(t *testing.T) {
	srv := newMockOCIRegistryServer(t)
	defer srv.Close()

	ctx := context.Background()
	tmpDir := t.TempDir()
	fpmPath := filepath.Join(tmpDir, "crm-16.0.2.fpm")
	writeTestFPMArchive(t, fpmPath, true)

	repoCfg := config.RepositoryConfig{
		Name:      "mock-oci",
		Type:      "oci",
		URL:       strings.TrimPrefix(srv.URL, "http://") + "/fpm",
		PlainHTTP: true,
	}
	appMeta := &metadata.AppMetadata{
		Org:                "frappe",
		AppName:            "crm",
		PackageVersion:     "16.0.2",
		Title:              "Frappe CRM",
		License:            "AGPLv3",
		PackageType:        "prod",
		CommitSHA:          "abcdef1234567",
		WheelPlatform:      "manylinux2014_x86_64",
		WheelPythonVersion: "3.14",
	}

	// 1. Push expanded OCI image to <repo>/images/frappe/crm:16.0.2
	imgDesc, imgRef, err := PushExpandedImage(ctx, repoCfg, fpmPath, appMeta, []string{appMeta.CommitSHA})
	require.NoError(t, err)
	assert.Contains(t, imgRef, "/fpm/images/frappe/crm:16.0.2")
	assert.NotEmpty(t, imgDesc.Digest)

	// 2. Push backwards-compatible .fpm OCI artifact to <repo>/frappe/crm:16.0.2
	pkgDesc, err := Push(ctx, repoCfg, fpmPath, appMeta, []string{appMeta.CommitSHA}, WithImageRef(imgRef))
	require.NoError(t, err)
	assert.NotEmpty(t, pkgDesc.Digest)

	// 3. Verify legacy .fpm manifest is completely intact + carries image_ref annotation
	resp, err := http.Get(srv.URL + "/v2/fpm/frappe/crm/manifests/16.0.2")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var legacyManifest ocispec.Manifest
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&legacyManifest))
	assert.Equal(t, ArtifactType, legacyManifest.ArtifactType)
	require.Len(t, legacyManifest.Layers, 1)
	assert.Equal(t, MediaTypePackage, legacyManifest.Layers[0].MediaType)
	assert.Equal(t, imgRef, legacyManifest.Annotations[AnnotationImageRef])

	// 4. Verify expanded OCI image manifest at /images/ path + commit SHA tag
	for _, tag := range []string{"16.0.2", "abcdef1234567"} {
		imgResp, err := http.Get(srv.URL + "/v2/fpm/images/frappe/crm/manifests/" + tag)
		require.NoError(t, err)
		var expandedManifest ocispec.Manifest
		err = json.NewDecoder(imgResp.Body).Decode(&expandedManifest)
		_ = imgResp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, imgResp.StatusCode)
		assert.Empty(t, expandedManifest.ArtifactType)
		assert.Equal(t, ocispec.MediaTypeImageConfig, expandedManifest.Config.MediaType)
		require.Len(t, expandedManifest.Layers, 2)
		assert.Equal(t, ocispec.MediaTypeImageLayerGzip, expandedManifest.Layers[0].MediaType)
		assert.Equal(t, ocispec.MediaTypeImageLayerGzip, expandedManifest.Layers[1].MediaType)
	}

	// 5. Verify existing Pull path still retrieves the exact .fpm archive bytes
	pulledPath := filepath.Join(tmpDir, "pulled.fpm")
	vm, err := Pull(ctx, repoCfg, "frappe", "crm", "16.0.2", pulledPath)
	require.NoError(t, err)
	require.NotNil(t, vm)

	origBytes, err := os.ReadFile(fpmPath)
	require.NoError(t, err)
	pulledBytes, err := os.ReadFile(pulledPath)
	require.NoError(t, err)
	assert.Equal(t, origBytes, pulledBytes)
}

func TestBuildExpandedImageInStore_DeterministicLayers(t *testing.T) {
	ctx := context.Background()
	fpmPath := filepath.Join(t.TempDir(), "crm-16.0.2.fpm")
	writeTestFPMArchive(t, fpmPath, true)

	appMeta := &metadata.AppMetadata{
		Org:                "frappe",
		AppName:            "crm",
		PackageVersion:     "16.0.2",
		PackageType:        "prod",
		WheelPlatform:      "manylinux2014_x86_64",
		WheelPythonVersion: "3.14",
	}

	buildAndRead := func() (ocispec.Manifest, ocispec.Image) {
		store := memory.New()
		desc, err := buildExpandedImageInStore(ctx, store, fpmPath, appMeta)
		require.NoError(t, err)

		rc, err := store.Fetch(ctx, desc)
		require.NoError(t, err)
		var m ocispec.Manifest
		require.NoError(t, json.NewDecoder(rc).Decode(&m))
		_ = rc.Close()

		crc, err := store.Fetch(ctx, m.Config)
		require.NoError(t, err)
		var cfg ocispec.Image
		require.NoError(t, json.NewDecoder(crc).Decode(&cfg))
		_ = crc.Close()
		return m, cfg
	}

	m1, c1 := buildAndRead()
	m2, c2 := buildAndRead()

	require.Len(t, m1.Layers, 2)
	require.Len(t, m2.Layers, 2)
	assert.Equal(t, m1.Layers[0].Digest, m2.Layers[0].Digest)
	assert.Equal(t, m1.Layers[1].Digest, m2.Layers[1].Digest)
	assert.Equal(t, c1.RootFS.DiffIDs, c2.RootFS.DiffIDs)
}

func TestBuildExpandedImageInStore_RejectsUnsafePaths(t *testing.T) {
	ctx := context.Background()
	appMeta := &metadata.AppMetadata{
		Org:            "frappe",
		AppName:        "crm",
		PackageVersion: "16.0.2",
		PackageType:    "prod",
	}

	t.Run("unsafe path in fpm archive", func(t *testing.T) {
		fpmPath := filepath.Join(t.TempDir(), "unsafe-app.fpm")
		f, err := os.Create(fpmPath)
		require.NoError(t, err)
		zw := zip.NewWriter(f)
		w, err := zw.Create("../escape.txt")
		require.NoError(t, err)
		_, err = w.Write([]byte("bad"))
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		require.NoError(t, f.Close())

		_, err = buildExpandedImageInStore(ctx, memory.New(), fpmPath, appMeta)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsafe path")
	})

	t.Run("unsafe path inside wheel", func(t *testing.T) {
		fpmPath := filepath.Join(t.TempDir(), "unsafe-wheel.fpm")
		f, err := os.Create(fpmPath)
		require.NoError(t, err)
		zw := zip.NewWriter(f)

		w, err := zw.Create("crm/hooks.py")
		require.NoError(t, err)
		_, err = w.Write([]byte("app_name = 'crm'\n"))
		require.NoError(t, err)

		whlBytes := buildTestWheelBytes(t, []struct {
			name string
			body string
			mode os.FileMode
		}{
			{name: "../evil.py", body: "bad", mode: 0o644},
		})
		ww, err := zw.Create("wheels/evil-1.0.0-py3-none-any.whl")
		require.NoError(t, err)
		_, err = ww.Write(whlBytes)
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		require.NoError(t, f.Close())

		_, err = buildExpandedImageInStore(ctx, memory.New(), fpmPath, appMeta)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsafe path")
	})
}

func TestPush_WithoutImageRefOmitsAnnotation(t *testing.T) {
	srv := newMockOCIRegistryServer(t)
	defer srv.Close()

	ctx := context.Background()
	fpmPath := filepath.Join(t.TempDir(), "crm-16.0.2.fpm")
	writeTestFPMArchive(t, fpmPath, false)

	repoCfg := config.RepositoryConfig{
		Name:      "mock-oci",
		Type:      "oci",
		URL:       strings.TrimPrefix(srv.URL, "http://") + "/fpm",
		PlainHTTP: true,
	}
	appMeta := &metadata.AppMetadata{
		Org:            "frappe",
		AppName:        "crm",
		PackageVersion: "16.0.2",
		PackageType:    "prod",
	}

	_, err := Push(ctx, repoCfg, fpmPath, appMeta, nil)
	require.NoError(t, err)

	resp, err := http.Get(srv.URL + "/v2/fpm/frappe/crm/manifests/16.0.2")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var manifest ocispec.Manifest
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&manifest))
	require.Len(t, manifest.Layers, 1)
	assert.Equal(t, MediaTypePackage, manifest.Layers[0].MediaType)
	_, hasImageRef := manifest.Annotations[AnnotationImageRef]
	assert.False(t, hasImageRef)
}
