export const copyText = async (text, input) => {
  if (typeof navigator.clipboard?.writeText === 'function') {
    try {
      await navigator.clipboard.writeText(text);
      return;
    } catch {
      // Clipboard permissions can reject writes even on HTTPS.
    }
  }

  if (!input?.isConnected || typeof document.execCommand !== 'function') {
    throw new Error('Clipboard unavailable');
  }

  // HTTP and older mobile browsers need a selected input in the active modal.
  const focused = document.activeElement;
  const { selectionStart, selectionEnd, selectionDirection } = input;
  try {
    input.focus({ preventScroll: true });
    input.select();
    input.setSelectionRange(0, text.length);
    if (!document.execCommand('copy')) throw new Error('Clipboard copy failed');
  } finally {
    input.setSelectionRange(selectionStart, selectionEnd, selectionDirection);
    focused?.focus({ preventScroll: true });
  }
};
