package telegram

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/Sharikfi/tg2sip-go/internal/core"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

type dhAPI struct {
	api
	generator int
}

func (f dhAPI) MessagesGetDhConfig(context.Context, *tg.MessagesGetDhConfigRequest) (tg.MessagesDhConfigClass, error) {
	return &tg.MessagesDhConfig{G: f.generator, P: []byte{1}, Random: []byte{2}}, nil
}

func TestDHGeneratorBounds(t *testing.T) {
	for _, generator := range []int{math.MinInt, -1, 0, 1, 2, 3, 4, 5, 6, 7, 8, math.MaxInt} {
		t.Run(fmt.Sprint(generator), func(t *testing.T) {
			a := &Adapter{api: dhAPI{generator: generator}}
			dh, err := a.DH(context.Background())
			valid := generator >= 2 && generator <= 7
			if (err == nil) != valid {
				t.Fatalf("generator=%d: %v", generator, err)
			}
			if valid && (int(dh.G) != generator || len(dh.P) != 1 || len(dh.Random) != 1) {
				t.Fatalf("DH config changed: %+v", dh)
			}
		})
	}
}

func TestConnectionRelayPortBounds(t *testing.T) {
	for _, port := range []int{math.MinInt, -1, 0, 1, 65535, 65536, math.MaxInt} {
		for _, kind := range []string{"legacy", "webrtc"} {
			t.Run(fmt.Sprintf("%s/%d", kind, port), func(t *testing.T) {
				var relay tg.PhoneConnectionClass = &tg.PhoneConnection{ID: 1, Port: port, PeerTag: []byte{3}}
				if kind == "webrtc" {
					relay = &tg.PhoneConnectionWebrtc{ID: 1, Port: port, Username: "user", Password: "password", Turn: true}
				}
				conn, err := connection(&tg.PhoneCall{Connections: []tg.PhoneConnectionClass{relay}})
				valid := port >= 1 && port <= 65535
				if (err == nil) != valid {
					t.Fatalf("port=%d: %v", port, err)
				}
				if valid && (len(conn.Servers) != 1 || int(conn.Servers[0].Port) != port || !conn.Servers[0].TURN) {
					t.Fatalf("relay conversion changed: %+v", conn)
				}
				if !valid && len(conn.Servers) != 0 {
					t.Fatalf("returned partial connection after invalid relay: %+v", conn)
				}
			})
		}
	}
}

type fakeAPI struct {
	api
	contacts                   []*tg.User
	resolved                   *tg.User
	imported                   *tg.User
	request                    func(*tg.PhoneRequestCallRequest) (*tg.PhonePhoneCall, error)
	deletes, imports, requests int
	getUsers                   func([]tg.InputUserClass) ([]tg.UserClass, error)
}

func (f *fakeAPI) ContactsGetContacts(context.Context, int64) (tg.ContactsContactsClass, error) {
	users := make([]tg.UserClass, len(f.contacts))
	for i, u := range f.contacts {
		users[i] = u
	}
	return &tg.ContactsContacts{Users: users}, nil
}
func (f *fakeAPI) ContactsResolvePhone(context.Context, string) (*tg.ContactsResolvedPeer, error) {
	if f.resolved == nil {
		return nil, errors.New("not found")
	}
	return &tg.ContactsResolvedPeer{Peer: &tg.PeerUser{UserID: f.resolved.ID}, Users: []tg.UserClass{f.resolved}}, nil
}
func (f *fakeAPI) ContactsImportContacts(ctx context.Context, in []tg.InputPhoneContact) (*tg.ContactsImportedContacts, error) {
	f.imports++
	if f.imported == nil {
		return &tg.ContactsImportedContacts{}, nil
	}
	return &tg.ContactsImportedContacts{Imported: []tg.ImportedContact{{ClientID: in[0].ClientID, UserID: f.imported.ID}}, Users: []tg.UserClass{f.imported}}, nil
}
func (f *fakeAPI) ContactsDeleteContacts(context.Context, []tg.InputUserClass) (tg.UpdatesClass, error) {
	f.deletes++
	return &tg.Updates{}, nil
}
func (f *fakeAPI) ContactsDeleteByPhones(context.Context, []string) (bool, error) {
	f.deletes++
	return true, nil
}
func TestImportedPeerWithoutHashIsRemoved(t *testing.T) {
	f := &fakeAPI{imported: &tg.User{ID: 7}}
	a := testAdapter(f)
	if _, err := a.Resolve(context.Background(), "+1234567"); err == nil {
		t.Fatal("missing access hash accepted")
	}
	if f.imports != 1 || f.deletes != 1 {
		t.Fatalf("imports=%d deletes=%d", f.imports, f.deletes)
	}
}

func (f *fakeAPI) PhoneRequestCall(ctx context.Context, r *tg.PhoneRequestCallRequest) (*tg.PhonePhoneCall, error) {
	f.requests++
	return f.request(r)
}
func (f *fakeAPI) PhoneDiscardCall(context.Context, *tg.PhoneDiscardCallRequest) (tg.UpdatesClass, error) {
	return &tg.Updates{}, nil
}
func (f *fakeAPI) UsersGetUsers(ctx context.Context, p []tg.InputUserClass) ([]tg.UserClass, error) {
	return f.getUsers(p)
}
func testAdapter(f *fakeAPI) *Adapter {
	return &Adapter{opts: Options{MinLayer: 92, MaxLayer: 92, Versions: []string{"13.0.0"}}, api: f, calls: make(map[int64]*call), peers: make(map[int64]tg.InputUser), targets: make(map[string]int64), prepared: make(map[string]*preparedContact), incoming: make(chan core.Incoming, 8)}
}
func waiting() *tg.PhonePhoneCall {
	return &tg.PhonePhoneCall{PhoneCall: &tg.PhoneCallWaiting{ID: 99, AccessHash: 77}}
}
func TestTemporaryContactLifetime(t *testing.T) {
	f := &fakeAPI{imported: &tg.User{ID: 7, AccessHash: 17, Phone: "1234567"}}
	f.request = func(*tg.PhoneRequestCallRequest) (*tg.PhonePhoneCall, error) {
		if f.deletes != 0 {
			t.Fatal("temporary contact deleted before requestCall")
		}
		return waiting(), nil
	}
	a := testAdapter(f)
	uid, cleanup, err := a.PrepareOutgoing(context.Background(), "+1234567")
	if err != nil || uid != 7 {
		t.Fatalf("prepare: %v %d", err, uid)
	}
	c, err := a.Outgoing(context.Background(), "+1234567", []byte{1}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.deletes != 0 {
		t.Fatal("deferred preparation cleanup removed active contact")
	}
	if err := c.Close(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if f.imports != 1 || f.deletes != 1 {
		t.Fatalf("imports=%d deletes=%d", f.imports, f.deletes)
	}
}
func TestPreparationFailureCleanup(t *testing.T) {
	f := &fakeAPI{imported: &tg.User{ID: 7, AccessHash: 17}}
	a := testAdapter(f)
	_, cleanup, err := a.PrepareOutgoing(context.Background(), "+1234567")
	if err != nil {
		t.Fatal(err)
	}
	_ = cleanup(context.Background())
	_ = cleanup(context.Background())
	if f.deletes != 1 {
		t.Fatalf("cleanup count %d", f.deletes)
	}
}
func TestOriginalContactNeverChanged(t *testing.T) {
	for _, name := range []string{"Alice", "tg2sip"} {
		t.Run(name, func(t *testing.T) {
			f := &fakeAPI{contacts: []*tg.User{{ID: 7, AccessHash: 17, Phone: "1234567", FirstName: name}}}
			a := testAdapter(f)
			r, err := a.resolve(context.Background(), "+1234567", true)
			if err != nil {
				t.Fatal(err)
			}
			if r.temporary || f.imports != 0 || f.deletes != 0 {
				t.Fatal("original contact mutated")
			}
		})
	}
}
func TestReadOnlyResolution(t *testing.T) {
	f := &fakeAPI{resolved: &tg.User{ID: 7, AccessHash: 17}}
	a := testAdapter(f)
	uid, err := a.Resolve(context.Background(), "+1234567")
	if err != nil || uid != 7 {
		t.Fatalf("resolve: %d %v", uid, err)
	}
	if f.imports != 0 || f.deletes != 0 {
		t.Fatal("read-only resolution mutated contacts")
	}
}
func TestInvalidPeerRetriesExactlyOnce(t *testing.T) {
	f := &fakeAPI{resolved: &tg.User{ID: 7, AccessHash: 17}, imported: &tg.User{ID: 7, AccessHash: 18}}
	f.request = func(r *tg.PhoneRequestCallRequest) (*tg.PhonePhoneCall, error) {
		if f.requests == 1 {
			return nil, &tgerr.Error{Code: 400, Message: "USER_ID_INVALID", Type: "USER_ID_INVALID"}
		}
		if r.UserID.(*tg.InputUser).AccessHash != 18 {
			t.Fatal("stale peer reused")
		}
		return waiting(), nil
	}
	a := testAdapter(f)
	c, err := a.Outgoing(context.Background(), "+1234567", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if f.requests != 2 || f.imports != 1 {
		t.Fatalf("requests=%d imports=%d", f.requests, f.imports)
	}
	_ = c.Close(context.Background(), false)
	if f.deletes != 1 {
		t.Fatal("retry temporary contact not cleaned")
	}
}
func TestRequestFailureCleansTemporary(t *testing.T) {
	f := &fakeAPI{imported: &tg.User{ID: 7, AccessHash: 17}}
	f.request = func(*tg.PhoneRequestCallRequest) (*tg.PhonePhoneCall, error) {
		return nil, errors.New("privacy restriction")
	}
	a := testAdapter(f)
	_, err := a.Outgoing(context.Background(), "+1234567", nil, false)
	if err == nil || f.requests != 1 || f.deletes != 1 {
		t.Fatalf("err=%v requests=%d deletes=%d", err, f.requests, f.deletes)
	}
}
func TestEarlyCallUpdatesAreCorrelated(t *testing.T) {
	f := &fakeAPI{resolved: &tg.User{ID: 7, AccessHash: 17}}
	a := testAdapter(f)
	f.request = func(*tg.PhoneRequestCallRequest) (*tg.PhonePhoneCall, error) {
		_ = a.onPhoneCall(context.Background(), tg.Entities{}, &tg.UpdatePhoneCall{PhoneCall: &tg.PhoneCallAccepted{ID: 999, GB: []byte{9}}})
		_ = a.onPhoneCall(context.Background(), tg.Entities{}, &tg.UpdatePhoneCall{PhoneCall: &tg.PhoneCallAccepted{ID: 99, GB: []byte{1}}})
		_ = a.onSignaling(context.Background(), tg.Entities{}, &tg.UpdatePhoneCallSignalingData{PhoneCallID: 99, Data: []byte{2}})
		return waiting(), nil
	}
	c, err := a.Outgoing(context.Background(), "+1234567", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Accepted(context.Background())
	if err != nil || len(b) != 1 || b[0] != 1 {
		t.Fatalf("accepted %v %v", b, err)
	}
	select {
	case b := <-c.Signaling():
		if b[0] != 2 {
			t.Fatal("wrong signaling")
		}
	default:
		t.Fatal("lost early signaling")
	}
}
func TestIncomingCancelBeforeAdoption(t *testing.T) {
	a := testAdapter(&fakeAPI{})
	p := &tg.PhoneCallRequested{ID: 99, AccessHash: 77, AdminID: 7}
	_ = a.onPhoneCall(context.Background(), tg.Entities{}, &tg.UpdatePhoneCall{PhoneCall: p})
	_ = a.onPhoneCall(context.Background(), tg.Entities{}, &tg.UpdatePhoneCall{PhoneCall: &tg.PhoneCallDiscarded{ID: 99}})
	in := <-a.incoming
	if _, err := a.Incoming(context.Background(), in); err == nil {
		t.Fatal("cancelled call adopted")
	}
	if len(a.calls) != 0 {
		t.Fatal("cancelled call still tracked")
	}
}

func TestDiscardedCallDoesNotDiscardAgain(t *testing.T) {
	a := testAdapter(nil)
	c := newCall(a, 99, 77, 7)
	a.calls[99] = c
	c.update(&tg.PhoneCallDiscarded{ID: 99, Reason: &tg.PhoneCallDiscardReasonBusy{}})
	if c.DiscardReason() != "*tg.PhoneCallDiscardReasonBusy" {
		t.Fatal("discard reason lost")
	}
	if err := c.Close(context.Background(), false); err != nil || len(a.calls) != 0 {
		t.Fatalf("cleanup: %v", err)
	}
}
func TestRecallRestart(t *testing.T) {
	path := t.TempDir() + "/test.json"
	a := testAdapter(nil)
	a.opts.SessionPath = path
	a.rememberUser(&tg.User{ID: 12345, AccessHash: 99})
	if err := a.SaveCaller("101", 12345); err != nil {
		t.Fatal(err)
	}
	b := testAdapter(nil)
	b.opts.SessionPath = path
	if v, err := b.Recall("102"); err != nil || v != "" {
		t.Fatal("unexpected recall", err)
	}
	v, err := b.Recall("101")
	if err != nil || v != "12345" {
		t.Fatal("lost recall", err)
	}
	r, err := b.resolve(t.Context(), v, false)
	if err != nil || r.peer.AccessHash != 99 {
		t.Fatal("lost peer", err)
	}
}

func TestBoundedSignaling(t *testing.T) {
	c := newCall(nil, 1, 1, 1)
	for i := 0; i < 65; i++ {
		c.signal([]byte{1})
	}
	select {
	case <-c.Done():
	default:
		t.Fatal("overflow must terminate call")
	}
}
func TestMalformedRequestResponseCleansTemporary(t *testing.T) {
	for _, response := range []*tg.PhonePhoneCall{nil, {}, {PhoneCall: &tg.PhoneCallDiscarded{ID: 99}}} {
		f := &fakeAPI{imported: &tg.User{ID: 7, AccessHash: 17}}
		f.request = func(*tg.PhoneRequestCallRequest) (*tg.PhonePhoneCall, error) { return response, nil }
		a := testAdapter(f)
		if _, err := a.Outgoing(context.Background(), "+1234567", nil, false); err == nil {
			t.Fatal("malformed response accepted")
		}
		if f.deletes != 1 || len(a.calls) != 0 || a.pending != nil {
			t.Fatalf("cleanup: deletes=%d calls=%d pending=%v", f.deletes, len(a.calls), a.pending)
		}
	}
}

func TestInvalidPeerRetryStopsAfterSecondRejection(t *testing.T) {
	f := &fakeAPI{resolved: &tg.User{ID: 7, AccessHash: 17}, imported: &tg.User{ID: 7, AccessHash: 18}}
	f.request = func(*tg.PhoneRequestCallRequest) (*tg.PhonePhoneCall, error) {
		return nil, &tgerr.Error{Code: 400, Message: "PEER_ID_INVALID", Type: "PEER_ID_INVALID"}
	}
	a := testAdapter(f)
	if _, err := a.Outgoing(context.Background(), "+1234567", nil, false); err == nil {
		t.Fatal("rejected call accepted")
	}
	if f.requests != 2 || f.deletes != 1 {
		t.Fatalf("requests=%d deletes=%d", f.requests, f.deletes)
	}
}

func TestPeerCacheBounded(t *testing.T) {
	a := testAdapter(&fakeAPI{})
	for i := 1; i < 2000; i++ {
		a.remember([]tg.UserClass{&tg.User{ID: int64(i), AccessHash: 1, Username: "u"}})
	}
	if len(a.peers) > peerLimit || len(a.targets) > peerLimit {
		t.Fatal("peer cache unbounded")
	}
}
