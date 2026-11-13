export function Window() {
  return (
    <div style={{ position: "absolute", inset: 0, background: "#ff0000" }}>
      <div id="viewport" style={{ position: "absolute", inset: 100 }} />
    </div>
  );
}
