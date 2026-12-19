// The port over Tauri's invoke and Channel. Imported only inside the app.

import { Channel, invoke } from "@tauri-apps/api/core";
import { COMMANDS, type Port } from "./port";
import type { Event, Reply } from "./types";

export function tauriPort(): Port {
  return {
    subscribe(listener) {
      // A fresh channel per stream; events of an older one carry its stream
      // name and the store ignores them.
      const channel = new Channel<Event>()
      channel.onmessage = listener
      return invoke<Reply>(COMMANDS.subscribe, { channel })
    },
    ack: (ask) => invoke<Reply>(COMMANDS.ack, { ask }),
    older: (ask) => invoke<Reply>(COMMANDS.older, { ask }),
    body: (ask) => invoke<Reply>(COMMANDS.body, { ask }),
    patch: (ask) => invoke<Reply>(COMMANDS.patch, { ask }),
    draft: (ask) => invoke<Reply>(COMMANDS.draft, { ask }),
    answer: (ask) => invoke<Reply>(COMMANDS.answer, { ask }),
  }
}
