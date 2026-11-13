import { useEffect } from "react";

declare global {
  interface Window {
    keysHeard?: number;
  }
}

export function Listening() {
  useEffect(() => {
    const hear = () => {
      window.keysHeard = (window.keysHeard ?? 0) + 1;
    };
    window.addEventListener("moviefilm:key", hear);
    return () => window.removeEventListener("moviefilm:key", hear);
  }, []);
  return (
    <div style={{ position: "absolute", inset: 0, background: "#ff0000" }}>
      <div id="viewport" style={{ position: "absolute", left: 100, top: 60, width: 440, height: 200 }} />
    </div>
  );
}
