import { useEffect, useRef } from "react";
import { activeWebCustomization } from "../api/client";
import { loadSession } from "../auth/storage";

export function useWebCustomization(token?: string) {
  const scriptLoaded = useRef(false);
  useEffect(() => {
    // The editor opens in a fresh document so a broken theme can be repaired.
    if (!token || window.location.pathname === "/web-customization") return;
    const abort = new AbortController();
    let style: HTMLStyleElement | undefined;
    let script: HTMLScriptElement | undefined;
    activeWebCustomization(token, abort.signal).then(value => {
      if (abort.signal.aborted || loadSession()?.token !== token) return;
      if (value.css) {
        style = document.createElement("style");
        style.textContent = value.css;
        document.head.appendChild(style);
      }
      if (value.javascript) {
        script = document.createElement("script");
        script.textContent = value.javascript;
        scriptLoaded.current = true;
        document.body.appendChild(script);
      }
    }).catch(() => {
      // Customizations are optional. The settings editor reports read errors.
    });
    return () => { abort.abort(); style?.remove(); script?.remove(); };
  }, [token]);
  return scriptLoaded;
}
