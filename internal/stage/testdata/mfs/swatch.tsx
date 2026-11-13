type SwatchProps = { args: { label?: string }; state: string };

export function Swatch({ args, state }: SwatchProps) {
  const background = state === "blue" ? "#0000ff" : "#ff0000";
  return <div style={{ position: "absolute", inset: 0, background }}>{args.label}</div>;
}
