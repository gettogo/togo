use super::{Error, Trace};
use serde_json::json;
use std::collections::BTreeSet;

pub(super) fn check(number: usize, t: &Trace) {
    let r = &t.replies;
    match number {
        1 => {
            assert!(r[&1]["capabilities"]
                .as_array()
                .unwrap()
                .contains(&json!("workspace.v1")));
            assert_eq!(r[&2]["routes"], json!([{"agent":"pi","route":"terminal"}]));
            assert_eq!(r[&2]["hostId"], "h1");
            assert_eq!(r[&2]["epoch"], "e1");
        }
        2 => {
            assert_eq!(r[&3]["state"], "refused");
            assert_eq!(r[&3]["reason"], "conflict");
            assert_eq!(r[&3]["currentRev"], "d8");
        }
        3 => {
            assert!(!r.contains_key(&4));
            assert_eq!(r[&6]["state"], "accepted");
            assert_eq!(t.row("receipt", "k2")["state"], "applied");
            assert_eq!(t.row("message", "m9")["state"], "complete");
            assert_eq!(t.row("message", "m9")["position"], "009");
            assert_eq!(t.row("draft", "c1")["text"], "");
        }
        4 => {
            assert_eq!(r[&7]["state"], "accepted");
            assert_eq!(r[&7]["requestId"], "q1");
            assert_eq!(r[&8]["reason"], "already_claimed");
        }
        5 => {
            assert_eq!(r[&10]["state"], "applied");
            assert_eq!(r[&11]["resolution"], "arrived");
            assert_eq!(r[&11]["state"], "uncertain");
        }
        6 => {
            assert_eq!(r[&12]["blockingRequestId"], "q2");
            assert_eq!(r[&13]["state"], "uncertain");
            assert_eq!(r[&14]["originalCommandId"], "k6");
            assert_eq!(r[&14]["messageId"], "m10");
            assert_eq!(r[&15]["reason"], "conflict");
        }
        7 => {
            assert_eq!(t.cursor, "s7");
            assert_eq!(t.rows.len(), 6);
            assert_eq!(t.row("draft", "c2")["text"], "Retry Δ\n100%");
            assert_eq!(t.row("receipt", "k6")["blockingRequestId"], "q2");
        }
        8 => {
            assert_eq!(t.row("request", "q2")["state"], "answered");
            assert_eq!(t.row("request", "q2")["commandId"], "a1");
            assert_eq!(t.row("receipt", "a1")["state"], "applied");
            assert_eq!(t.row("receipt", "k6")["state"], "accepted");
            assert!(t.row("receipt", "k6").get("holdReason").is_none());
        }
        9 | 10 => {
            let (reason, state) = if number == 9 {
                ("original_applied", "complete")
            } else {
                ("possible_duplicate", "uncertain")
            };
            assert_eq!(t.row("receipt", "k6")["state"], "applied");
            assert_eq!(t.row("receipt", "k7")["reason"], reason);
            assert_eq!(t.row("message", "m10")["state"], state);
        }
        11 => {
            assert_eq!(t.errors[&30], Error::Expired);
            assert_eq!(t.cursor, "fresh");
        }
        12 => {
            assert_eq!(t.errors[&33], Error::Expired);
            assert_eq!(r[&2]["epoch"], "e2");
            assert_eq!(r[&2]["hostId"], "h1");
            assert_eq!(t.cursor, "p1");
        }
        13 => {
            assert_eq!(t.errors[&36], Error::Invalid);
            assert_eq!(r[&35], r[&37]);
        }
        14 | 15 => {
            assert!(!r[&1]["capabilities"]
                .as_array()
                .unwrap()
                .contains(&json!("workspace.v1")));
            assert_eq!(r.len(), 1);
        }
        16 => {
            assert_eq!(t.errors[&38], Error::Expired);
            assert_eq!(t.cursor, "p8");
        }
        17 => {
            assert_eq!(t.older[0]["position"], "9007199254740993");
            assert_eq!(t.cursor, "p11");
        }
        18 => {
            assert_eq!(r[&50]["conversationId"], "c2");
            assert_eq!(r[&51]["draftId"], "c2");
            assert_eq!(r[&52]["messageId"], "m10");
            assert_eq!(r[&53]["state"], "accepted");
            assert_eq!(r[&53]["runId"], "u2");
        }
        19 => {
            assert_eq!(t.reset.as_deref(), Some("frame_limit"));
            assert_eq!(t.body, "First\nLast");
            assert_eq!(t.row("message", "m15")["position"], "9223372036854775807");
        }
        20 => {
            assert_eq!(r[&70]["id"], "k2");
            assert_eq!(r[&70]["state"], "accepted");
            assert_eq!(r[&71]["id"], "k2");
            assert_eq!(r[&71]["state"], "applied");
        }
        21 => {
            let kinds: BTreeSet<_> = t
                .rows
                .values()
                .filter(|v| v["kind"] == "message")
                .map(|v| v["item"]["kind"].as_str().unwrap())
                .collect();
            assert_eq!(kinds.len(), 12);
            assert_eq!(t.row("message", "rich11")["requestId"], "r_abcdefghij");
            assert_eq!(t.row("message", "rich12")["requestId"], "r_klmnopqrst");
            assert_eq!(t.row("conversation", "c2")["status"]["model"], "demo");
        }
        22 => {
            assert_eq!(
                t.grow,
                vec![
                    json!({"key":{"kind":"message","id":"rich13"},"rev":"2","from":1,"text":"a"}),
                    json!({"key":{"kind":"message","id":"rich13"},"rev":"3","from":2,"text":"bc"}),
                ]
            );
            let row = t.row("message", "rich13");
            assert_eq!(row["item"]["assistant"]["text"], "Δabc");
            assert_eq!(row["state"], "complete");
        }
        23 => {
            assert_eq!(t.cursor, "p83");
            assert_eq!(t.row("message", "rich13")["rev"], "4");
            assert_eq!(t.row("message", "rich13")["state"], "complete");
            assert!(t.grow.is_empty());
            assert_eq!(r[&81]["cursor"], "p84");
        }
        24 => {
            assert_eq!(t.row("conversation", "c5")["title"], "Fix the checkout");
            assert_eq!(t.row("request", "q9")["conversationId"], "c5");
            assert_eq!(t.row("request", "q9")["state"], "open");
            assert_eq!(r[&80]["state"], "accepted");
        }
        25 => {
            assert_eq!(t.row("conversation", "c6")["supersededBy"], "c1");
            assert_eq!(t.row("request", "q12")["conversationId"], "c1");
            assert_eq!(t.row("message", "m44")["conversationId"], "c1");
            assert_eq!(t.row("draft", "c1")["text"], "and the retry limit");
            assert_eq!(r[&81]["reason"], "conversation_merged");
            assert_eq!(r[&82]["state"], "accepted");
            assert_eq!(r[&82]["blockingRequestId"], "q12");
        }
        26 => {
            assert_eq!(t.row("conversation", "c6")["history"], "complete");
            assert_eq!(t.row("conversation", "c6")["latestMessageId"], "m6");
            assert_eq!(t.row("request", "q6")["state"], "open");
            assert_eq!(t.row("conversation", "c7")["history"], "unavailable");
        }
        27 => {
            assert_eq!(t.row("conversation", "c8")["history"], "loading");
            assert_eq!(t.row("conversation", "c8")["latestMessageId"], "m8");
        }
        28 => {
            assert_eq!(t.row("receipt", "k3")["state"], "applied");
            assert_eq!(t.row("receipt", "k4")["reason"], "closed_otherwise");
            assert_eq!(t.row("receipt", "k5")["reason"], "closed_unknown");
            assert_eq!(t.row("request", "q1")["outcome"]["decision"], "allowed");
            assert_eq!(t.row("request", "q2")["outcome"]["decision"], "denied");
            assert_eq!(t.row("request", "q4")["state"], "expired");
            assert!(t.row("request", "q4").get("outcome").is_none());
        }
        29 => {
            assert_eq!(t.row("request", "q7")["responseMode"], "terminal");
            assert_eq!(r[&21]["reason"], "terminal_only");
            assert_eq!(r[&22]["reason"], "answered_elsewhere");
        }
        30 => {
            let a = t.row("conversation", "c1");
            let b = t.row("conversation", "c2");
            assert_eq!(a["projectName"], "app");
            assert_eq!(b["projectName"], "app");
            assert_ne!(a["projectId"], b["projectId"]);
            assert_eq!(a["activeRunId"], "live");
            for (id, state) in [("r1", "completed"), ("r2", "failed"), ("r3", "stopped")] {
                assert_eq!(t.row("run", id)["phase"], state);
            }
        }
        31 => {
            assert_eq!(r[&1]["state"], "accepted");
            assert_eq!(r[&2]["state"], "settled");
            assert_eq!(r[&2]["reason"], "sent_only");
            assert_eq!(r[&2]["messageId"], "m1");
            assert!(r[&2].get("requestId").is_none());
        }
        _ => panic!("unrecognised workspace trace {number}"),
    }
}
