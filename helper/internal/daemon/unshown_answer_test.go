package daemon

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/mailbox"
	"github.com/gettogo/togo/helper/internal/seal"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

type planPane struct {
	screen string
	keys   int
}

func (p *planPane) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (p *planPane) CapturePane(context.Context, string) (string, error)      { return p.screen, nil }
func (p *planPane) PasteText(context.Context, string, string) error          { p.keys++; return nil }
func (p *planPane) SendKeys(context.Context, string, bool, ...string) error {
	p.keys++
	p.screen = "" // the dialog leaves
	return nil
}

type noEvents struct{}

func (noEvents) Publish(string, *string, any) {}

// A signed answer from a notification or a Watch, as the mailbox brings
// it, cannot approve a plan or a file change the request does not show.
func TestASignedAnswerCannotApproveWhatIsNotShown(t *testing.T) {
	for _, screen := range []string{"copilot/real-plan-review", "kimi/real-plan-review", "cursor/real-plan-ready", "droid/real-spec-approval-80x24", "cline/real-permission-edit"} {
		b, err := os.ReadFile("../detect/testdata/" + screen + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		p, ok := detect.Detect(string(b))
		if !ok {
			t.Fatal("no prompt on " + screen)
		}
		pane := &planPane{screen: string(b)}
		c := &Components{Approvals: approval.New(approval.Config{Tmux: pane, Pub: noEvents{}})}
		c.Approvals.PromptSeen(t.Context(), "s_aaaaaaaaaa", p)
		id := c.Approvals.Pending("")[0].RequestID

		private, public, err := seal.GenerateX25519()
		if err != nil {
			t.Fatal(err)
		}
		verify, sign, _ := ed25519.GenerateKey(rand.Reader)
		keys := mailbox.Keys{HostID: "host", Private: private}
		now := time.Now()
		denied := 0
		for _, o := range p.Options {
			if o.Role == wire.RoleDeny {
				denied = o.N
			}
		}
		for i, d := range []string{"approve", "option:1", "option:2", "option:3", "deny"} {
			if d == wire.DecisionOption+":"+strconv.Itoa(denied) {
				continue
			}
			ts := now.UnixMilli() + int64(i)
			plain, _ := json.Marshal(wire.AnswerPlaintext{RequestID: id, Decision: d, TS: ts, DeviceID: "phone-1",
				Sig: base64.RawURLEncoding.EncodeToString(ed25519.Sign(sign, wire.ApprovalSignedBytes(keys.HostID, id, d, ts)))})
			sealed, err := seal.Seal(public, plain, seal.LabelAnswer, []byte(keys.HostID))
			if err != nil {
				t.Fatal(err)
			}
			// A verifier takes one answer for a request: each has its own.
			v := mailbox.NewVerifier(keys, func() []mailbox.Device { return []mailbox.Device{{DeviceID: "phone-1", ApprovalKey: verify}} }, c.pendingOptions, func() time.Time { return now })
			deny := d == wire.DecisionDeny
			req, decision, err := v.Verify(sealed)
			if err == nil {
				err = c.Approvals.Answer(t.Context(), req, decision, wire.ByPhone)
			}
			if deny != (err == nil) || deny != (pane.keys > 0) {
				t.Errorf("%s: %s: %v, %d keys", screen, d, err, pane.keys)
			}
		}
	}
}
