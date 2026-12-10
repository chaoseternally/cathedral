import { onBeforeUnmount, ref } from 'vue';

/** Transient status line shown in the top bar. */
export function useNotices() {
  const uiNotice = ref('');
  let timer: number | undefined;

  function showNotice(text: string) {
    uiNotice.value = text;
    window.clearTimeout(timer);
    timer = window.setTimeout(() => {
      uiNotice.value = '';
    }, 5000);
  }

  function dismissNotice() {
    window.clearTimeout(timer);
    uiNotice.value = '';
  }

  function dispose() {
    window.clearTimeout(timer);
    uiNotice.value = '';
  }

  onBeforeUnmount(dispose);

  return { uiNotice, showNotice, dismissNotice, dispose };
}
