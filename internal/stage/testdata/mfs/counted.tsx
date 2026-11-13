import { useEffect } from "react";

declare global {
  interface Window {
    framesMounted?: number;
  }
}

export function Counted() {
  useEffect(() => {
    window.framesMounted = (window.framesMounted ?? 0) + 1;
  }, []);
  return (
    <div style={{ position: "absolute", inset: 0, background: "#ff0000" }}>
      <div id="viewport" style={{ position: "absolute", left: 100, top: 60, width: 440, height: 200 }} />
    </div>
  );
}
