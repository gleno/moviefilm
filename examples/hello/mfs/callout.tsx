type CalloutProps = { args: { text: string } };

const style = `
.callout { position: absolute; inset: 0; display: flex; align-items: center; justify-content: center; box-sizing: border-box; padding: 0 1em; background: #fca311; color: #14213d; border-radius: 14px; font: 600 3.2vh system-ui, sans-serif; text-align: center; box-shadow: 0 8px 24px rgba(0, 0, 0, 0.25); animation: callout-in 300ms ease }
@keyframes callout-in { from { opacity: 0; transform: translateY(8px) } to { opacity: 1; transform: none } }
`;

export function Callout({ args }: CalloutProps) {
  return (
    <div className="callout">
      <style>{style}</style>
      {args.text}
    </div>
  );
}
