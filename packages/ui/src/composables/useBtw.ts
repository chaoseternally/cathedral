import { shallowRef, type ShallowRef } from 'vue';
import { api } from '../api';
import { applyBtwEvent, startBtwState, type BtwEventLike, type BtwState } from '../btw';
import { errorMessage } from '../lib/errors';

/**
 * The one-shot side-chat overlays, keyed by session. A new `/btw` replaces
 * the previous overlay wholesale (the daemon cancels the superseded run);
 * closing an overlay cancels its run too. Nothing here persists: closing
 * the pane or reloading simply drops the transient state.
 */
export function useBtw(deps: { showNotice(text: string): void }) {
  const btwBySession = shallowRef<Record<string, BtwState | null>>({});

  function setBtw(sessionId: string, state: BtwState | null) {
    btwBySession.value = { ...btwBySession.value, [sessionId]: state };
  }

  function current(sessionId: string): BtwState | null {
    return btwBySession.value[sessionId] ?? null;
  }

  /** Folds one live-feed frame into the session's overlay, if it is a btw frame. */
  function applyBtwWsEvent(ev: BtwEventLike) {
    if (!ev.session_id || !ev.type.startsWith('btw_')) return;
    const state = current(ev.session_id);
    const next = applyBtwEvent(state, ev);
    if (next !== state) setBtw(ev.session_id, next);
  }

  async function startBtw(sessionId: string, question: string) {
    setBtw(sessionId, startBtwState(sessionId, question));
    try {
      const res = await api.startBtw(sessionId, question);
      // Frames may already have bound the id (btw_started beats the 202).
      const state = current(sessionId);
      if (state) {
        setBtw(sessionId, {
          ...state,
          btw_id: state.btw_id || res.btw_id,
          status: state.status === 'running' ? 'running' : state.status,
        });
      }
    } catch (error) {
      const message = errorMessage(error);
      const state = current(sessionId);
      if (state && state.status === 'running') {
        setBtw(sessionId, { ...state, status: 'error', error: message });
      } else {
        deps.showNotice('/btw: ' + message);
      }
    }
  }

  async function cancelBtw(sessionId: string) {
    try {
      await api.cancelBtw(sessionId);
    } catch {
      // The overlay also closes locally; a daemon that already ended the
      // run answers cancelled:false, which is fine.
    }
  }

  function closeBtw(sessionId: string) {
    const state = current(sessionId);
    setBtw(sessionId, null);
    if (state?.status === 'running') void cancelBtw(sessionId);
  }

  return { btwBySession, startBtw, cancelBtw, closeBtw, applyBtwWsEvent };
}

export type BtwStore = ReturnType<typeof useBtw>;
