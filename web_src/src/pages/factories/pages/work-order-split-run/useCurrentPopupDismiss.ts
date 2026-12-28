import { useCallback, useEffect, useRef } from "react";

export function useCurrentPopupDismiss(popupKey: string | undefined, onClose: (() => void) | undefined) {
  const activePopupKey = useRef(popupKey);
  const mounted = useRef(false);

  useEffect(() => {
    activePopupKey.current = popupKey;
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, [popupKey]);

  return useCallback(() => {
    if (!mounted.current || activePopupKey.current !== popupKey) {
      return;
    }
    onClose?.();
  }, [onClose, popupKey]);
}
