type CalloutProps = { args: { text: string } };

export function Callout({ args }: CalloutProps) {
  return <div style={{ position: "absolute", inset: 0, background: "#ff00ff" }}>{args.text}</div>;
}
