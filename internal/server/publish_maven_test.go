package server

import (
	"crypto/sha1" //nolint:gosec // G505: Maven's own checksum, compared in the test.
	"encoding/hex"
	"net/http"
	"strings"
	"testing"

	"github.com/ravinald/bodega/internal/manifest"
)

const (
	mvnDeployName = "org.example.bodega:widget"
	mvnDeployDir  = "/maven/org/example/bodega/widget/"
)

// Maven 3.9's mvn deploy of a jar, its sources and its POM, then what mvn
// dependency:get reads back: maven-metadata.xml generated from what bodega
// holds, its checksum, and each file with every checksum Maven or Gradle asks
// for.
func TestMavenDeployCapturedMaven39(t *testing.T) {
	s, _ := publishServer(t)
	reqs := replayAll(t, s, "maven39")

	meta := getPath(s, mvnDeployDir+"maven-metadata.xml")
	if meta.Code != http.StatusOK || !strings.Contains(meta.Body.String(), "<version>1.0.0</version>") ||
		!strings.Contains(meta.Body.String(), "<release>1.0.0</release>") {
		t.Fatalf("maven-metadata.xml = %d %s", meta.Code, meta.Body)
	}
	for _, c := range reqs {
		if strings.HasSuffix(c.Path, "maven-metadata.xml") && meta.Body.String() == string(c.body) {
			t.Error("maven-metadata.xml is the uploaded document; bodega generates it")
		}
	}
	sum := sha1.Sum(meta.Body.Bytes()) //nolint:gosec // G401: Maven's checksum.
	if rec := getPath(s, mvnDeployDir+"maven-metadata.xml.sha1"); rec.Body.String() != hex.EncodeToString(sum[:]) {
		t.Errorf("maven-metadata.xml.sha1 = %q, want the sha1 of the document served", rec.Body)
	}
	for _, c := range reqs {
		if strings.Contains(c.Path, "maven-metadata") || strings.HasSuffix(c.Path, ".sha1") || strings.HasSuffix(c.Path, ".md5") {
			continue
		}
		got := getPath(s, c.Path)
		if got.Code != http.StatusOK || got.Body.String() != string(c.body) {
			t.Errorf("%s = %d, %d bytes; want the %d bytes deployed", c.Path, got.Code, got.Body.Len(), len(c.body))
		}
		for _, comp := range manifest.MavenChecksumCompanions {
			if rec := getPath(s, c.Path+"."+comp); rec.Code != http.StatusOK || rec.Body.Len() == 0 {
				t.Errorf("%s.%s = %d", c.Path, comp, rec.Code)
			}
		}
	}
	pm, _ := s.store.GetPackage(t.Context(), manifest.TypeMaven, mvnDeployName)
	keys, err := manifest.ArtifactKeys(pm, pm.Versions[0])
	if err != nil || keys[0] != manifest.MavenKey("org/example/bodega/widget/1.0.0/widget-1.0.0.jar") {
		t.Errorf("artifact keys = %v, %v; want the jar first", keys, err)
	}
	assertPublishAdmitted(t, s, manifest.TypeMaven, mvnDeployName, "1.0.0",
		manifest.MavenKey("org/example/bodega/widget/1.0.0/widget-1.0.0.jar"),
		manifest.MavenKey("org/example/bodega/widget/1.0.0/widget-1.0.0.pom"),
		manifest.MavenKey("org/example/bodega/widget/1.0.0/widget-1.0.0-sources.jar"))
}

// A checksum that disagrees with the stored file is refused and takes the
// file back out of the deploy.
func TestMavenDeployChecksChecksums(t *testing.T) {
	s, _ := publishServer(t)
	for _, c := range loadCaptured(t, "maven39") {
		if strings.HasSuffix(c.Path, "widget-1.0.0.jar.sha1") {
			c.body = []byte(strings.Repeat("0", 40))
			rec := servePublish(s, c.request(publishWriteToken))
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "withdrawn") {
				t.Fatalf("wrong .sha1 = %d %s, want 400 saying the file was withdrawn", rec.Code, rec.Body)
			}
			if got := getPath(s, mvnDeployDir+"1.0.0/widget-1.0.0.jar"); got.Code != http.StatusNotFound {
				t.Errorf("withdrawn jar = %d, want 404", got.Code)
			}
			return
		}
		if rec := servePublish(s, c.request(publishWriteToken)); rec.Code != http.StatusCreated {
			t.Fatalf("%s = %d %s", c.Path, rec.Code, rec.Body)
		}
	}
	t.Fatal("no jar.sha1 in the capture")
}

// A sealed version takes nothing more, so a second deploy is refused at its
// first file; a file sent twice inside one deploy is refused too.
func TestMavenDeployImmutable(t *testing.T) {
	s, _ := publishServer(t)
	reqs := loadCaptured(t, "maven39")
	if rec := servePublish(s, reqs[0].request(publishWriteToken)); rec.Code != http.StatusCreated {
		t.Fatalf("first file = %d %s", rec.Code, rec.Body)
	}
	if rec := servePublish(s, reqs[0].request(publishWriteToken)); rec.Code != http.StatusConflict {
		t.Errorf("the same file twice in one deploy = %d %s, want 409", rec.Code, rec.Body)
	}
	for _, c := range reqs[1:] {
		if rec := servePublish(s, c.request(publishWriteToken)); rec.Code != http.StatusCreated {
			t.Fatalf("%s = %d %s", c.Path, rec.Code, rec.Body)
		}
	}
	for _, c := range reqs[:4] {
		if strings.HasSuffix(c.Path, ".sha1") || strings.HasSuffix(c.Path, ".md5") {
			continue
		}
		rec := servePublish(s, c.request(publishWriteToken))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "immutable") {
			t.Errorf("redeploy %s = %d %s, want 409", c.Path, rec.Code, rec.Body)
		}
	}
}

func TestMavenDeployRefusesSnapshot(t *testing.T) {
	s, _ := publishServer(t)
	c := loadCaptured(t, "maven39")[0]
	c.Path = mvnDeployDir + "1.1.0-SNAPSHOT/widget-1.1.0-20261207.120000-1.pom"
	rec := servePublish(s, c.request(publishWriteToken))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "snapshot deploys") {
		t.Errorf("SNAPSHOT deploy = %d %s, want 400 saying snapshots are not supported", rec.Code, rec.Body)
	}
	assertNothingPublished(t, s, manifest.TypeMaven)
}

func TestMavenDeployRefusesProxyEntry(t *testing.T) {
	for _, entry := range []string{mvnDeployName, "org.example.bodega:*"} {
		s, _ := publishServer(t)
		addVersion(t, s, manifest.TypeMaven, entry, manifest.VersionEntry{Version: "0.9.0", Mode: manifest.ModeProxy})
		rec := servePublish(s, loadCaptured(t, "maven39")[0].request(publishWriteToken))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), entry) || !strings.Contains(rec.Body.String(), "bodega pkg") {
			t.Errorf("deploy under proxy entry %s = %d %s, want 409 naming it and a bodega pkg command", entry, rec.Code, rec.Body)
		}
	}
}

// Once deployed, the coordinate answers from bodega alone: the upstream's
// metadata and its other versions are never merged in or fetched.
func TestMavenPublishedNameNeverMergesUpstream(t *testing.T) {
	s, _ := publishServer(t)
	up := newRecordingUpstream(t)
	up.route("/maven2/org/example/bodega/widget/maven-metadata.xml",
		"<metadata><versioning><versions><version>9.9.9</version></versions></versioning></metadata>")
	up.route("/maven2/org/example/bodega/widget/9.9.9/widget-9.9.9.jar", "upstream jar")
	s.cfg.MavenUpstreams = []string{up.ts.URL + "/maven2"}
	s.cache = CacheConfig{Enabled: true}
	if rec := getPath(s, mvnDeployDir+"maven-metadata.xml"); !strings.Contains(rec.Body.String(), "9.9.9") {
		t.Fatalf("before the deploy the proxy serves upstream: %d %s", rec.Code, rec.Body)
	}

	replayAll(t, s, "maven39")
	before := len(up.paths())
	if rec := getPath(s, mvnDeployDir+"maven-metadata.xml"); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "9.9.9") {
		t.Errorf("metadata after the deploy = %d %s, want 1.0.0 alone", rec.Code, rec.Body)
	}
	if rec := getPath(s, mvnDeployDir+"9.9.9/widget-9.9.9.jar"); rec.Code != http.StatusNotFound {
		t.Errorf("upstream's jar of a published coordinate = %d, want 404", rec.Code)
	}
	if after := up.paths(); len(after) != before {
		t.Errorf("the published coordinate reached upstream: %v", after[before:])
	}
}
