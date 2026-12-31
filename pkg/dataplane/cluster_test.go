package dataplane

// The cases below cover the cluster source the standalone deployment reads:
// a volume list, one volume, a missing one, and the two reads that must be
// reported instead of answered as an empty result (KOSD-C-38, KOSD-C-13).

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/tsic404/kosd/api/v1beta1"
)

// clusterClock is the instant the cluster cases observe at.
var clusterClock = time.Date(2026, 5, 4, 8, 0, 0, 0, time.UTC)

// volumeObject builds one stored volume object as the API server holds it.
func volumeObject(t *testing.T, namespace, name, owner, phase string) *unstructured.Unstructured {
	t.Helper()
	encoded, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&v1beta1.Volume{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1beta1.GroupVersion.String(), Kind: "Volume"},
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec:       v1beta1.VolumeSpec{Owner: owner},
		Status: v1beta1.VolumeStatus{
			ObjectStatus: v1beta1.ObjectStatus{Phase: phase},
		},
	})
	if err != nil {
		t.Fatalf("encode the volume %s/%s: %v", namespace, name, err)
	}
	return &unstructured.Unstructured{Object: encoded}
}

// fakeVolumes builds the cluster source over one fake client.
func fakeVolumes(now func() time.Time, objects ...*unstructured.Unstructured) (ClusterVolumes, *dynamicfake.FakeDynamicClient) {
	// The scheme stays empty: the fake then keeps the objects unstructured, the
	// shape the dynamic client returns and this source decodes.
	scheme := runtime.NewScheme()
	items := make([]runtime.Object, 0, len(objects))
	for _, object := range objects {
		items = append(items, object)
	}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{volumeResource: "VolumeList"}, items...)
	return ClusterVolumes{Dynamic: client, Now: now}, client
}

// TestClusterVolumes__listReturnsEveryVolumeAtOneObservationTime checks that one
// list reads every volume now, with the instant this source hands out.
func TestClusterVolumes__listReturnsEveryVolumeAtOneObservationTime(t *testing.T) {
	source, _ := fakeVolumes(func() time.Time { return clusterClock },
		volumeObject(t, "team", "docs", "alice", "Bound"),
		volumeObject(t, "team", "media", "bob", "Pending"),
	)
	observed, err := source.List(context.Background())
	if err != nil {
		t.Fatalf("List = %v, want the cluster's volumes", err)
	}
	if len(observed) != 2 {
		t.Fatalf("List returned %d volumes, want 2", len(observed))
	}
	owners := map[string]string{}
	for _, candidate := range observed {
		owners[candidate.Volume.Name] = candidate.Volume.Spec.Owner
		if !candidate.ObservedAt.Equal(clusterClock) {
			t.Fatalf("%s observedAt = %s, want %s", candidate.Volume.Name, candidate.ObservedAt, clusterClock)
		}
	}
	if owners["docs"] != "alice" || owners["media"] != "bob" {
		t.Fatalf("List returned owners %v, want the stored owners", owners)
	}
}

// TestClusterVolumes__getReportsAMissingVolumeSeparately checks that a volume
// the cluster does not hold is an answer, not a failure.
func TestClusterVolumes__getReportsAMissingVolumeSeparately(t *testing.T) {
	source, _ := fakeVolumes(func() time.Time { return clusterClock },
		volumeObject(t, "team", "docs", "alice", "Bound"))
	observed, found, err := source.Get(context.Background(), "team", "docs")
	if err != nil || !found {
		t.Fatalf("Get(team/docs) = %v %v, want the volume", found, err)
	}
	if observed.Volume.Spec.Owner != "alice" || !observed.ObservedAt.Equal(clusterClock) {
		t.Fatalf("Get(team/docs) = %+v, want the stored owner and this read's instant", observed)
	}
	if _, found, err := source.Get(context.Background(), "team", "missing"); found || err != nil {
		t.Fatalf("Get(team/missing) = %v %v, want a missing answer without an error", found, err)
	}
}

// TestClusterVolumes__namespaceBoundsListAndGet pins the installed backend's
// least-privilege scope: with a namespace set, list sees only that namespace
// and a single-volume read outside it is refused before any cluster read.
func TestClusterVolumes__namespaceBoundsListAndGet(t *testing.T) {
	source, client := fakeVolumes(func() time.Time { return clusterClock },
		volumeObject(t, "team", "docs", "alice", "Bound"),
		volumeObject(t, "other", "foreign", "bob", "Bound"),
	)
	source.Namespace = "team"
	observed, err := source.List(context.Background())
	if err != nil {
		t.Fatalf("List = %v, want the team volume", err)
	}
	if len(observed) != 1 || observed[0].Volume.Namespace != "team" || observed[0].Volume.Name != "docs" {
		t.Fatalf("List = %+v, want only team/docs", observed)
	}
	if _, found, err := source.Get(context.Background(), "team", "docs"); err != nil || !found {
		t.Fatalf("Get(team/docs) = %v %v, want the volume", found, err)
	}
	before := len(client.Actions())
	if _, found, err := source.Get(context.Background(), "other", "foreign"); found || !errors.Is(err, ErrVolumeOutOfScope) {
		t.Fatalf("Get(other/foreign) = %v %v, want ErrVolumeOutOfScope", found, err)
	}
	if len(client.Actions()) != before {
		t.Fatalf("out-of-scope Get made %d cluster actions, want none", len(client.Actions())-before)
	}
}

// TestClusterVolumes__refusesAnUnwiredClient checks that a deployment without
// cluster access answers the reason instead of an empty volume list.
func TestClusterVolumes__refusesAnUnwiredClient(t *testing.T) {
	source := ClusterVolumes{}
	if _, err := source.List(context.Background()); err == nil {
		t.Fatalf("List without a client = no error, want a refusal")
	}
	if _, _, err := source.Get(context.Background(), "team", "docs"); err == nil {
		t.Fatalf("Get without a client = no error, want a refusal")
	}
}

// TestClusterVolumes__reportAReadAndADecodeFailure checks the failures the
// source reports rather than hiding: the cluster read and the object decode.
func TestClusterVolumes__reportAReadAndADecodeFailure(t *testing.T) {
	source, client := fakeVolumes(func() time.Time { return clusterClock })
	client.PrependReactor("list", "volumes", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("cluster unreachable")
	})
	if _, err := source.List(context.Background()); err == nil || !strings.Contains(err.Error(), "list volumes") {
		t.Fatalf("List = %v, want the read failure named", err)
	}

	broken := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": v1beta1.GroupVersion.String(),
		"kind":       "Volume",
		"metadata":   map[string]any{"namespace": "team", "name": "broken"},
		"spec":       "not-an-object",
	}}
	decoding, _ := fakeVolumes(func() time.Time { return clusterClock }, broken)
	if _, err := decoding.List(context.Background()); err == nil || !strings.Contains(err.Error(), "decode volume broken") {
		t.Fatalf("List of an undecodable volume = %v, want the decode failure named", err)
	}
	if _, _, err := decoding.Get(context.Background(), "team", "broken"); err == nil {
		t.Fatalf("Get of an undecodable volume = no error, want the decode failure")
	}

	unsaved, unsavedClient := fakeVolumes(func() time.Time { return clusterClock })
	unsavedClient.PrependReactor("get", "volumes", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "kos.tsic.top", Resource: "volumes"},
			"docs", errors.New("not allowed"))
	})
	if _, _, err := unsaved.Get(context.Background(), "team", "docs"); err == nil ||
		!strings.Contains(err.Error(), "read volume team/docs") {
		t.Fatalf("Get = %v, want the read failure named", err)
	}
}

// TestClusterVolumes__observationClockDefaultsToNow checks the clock a source
// without an injected one reads.
func TestClusterVolumes__observationClockDefaultsToNow(t *testing.T) {
	before := time.Now()
	got := ClusterVolumes{}.now()
	after := time.Now()
	if got.Before(before) || got.After(after) {
		t.Fatalf("now() = %s, want the wall clock between %s and %s", got, before, after)
	}
	injected := ClusterVolumes{Now: func() time.Time { return clusterClock }}
	if !injected.now().Equal(clusterClock) {
		t.Fatalf("now() = %s, want the injected instant %s", injected.now(), clusterClock)
	}
}
