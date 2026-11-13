type WindowProps = { args: { title?: string } };

const style = `
.window-backdrop { position: absolute; inset: 0; background: linear-gradient(135deg, #14213d, #274690); font-family: system-ui, sans-serif }
.window { position: absolute; inset: 5vh 5vw; display: flex; flex-direction: column; border-radius: 14px; overflow: hidden; background: #fff; box-shadow: 0 24px 60px rgba(0, 0, 0, 0.45) }
.window-bar { flex: none; height: 5vh; display: flex; align-items: center; gap: 0.9vh; padding: 0 1.6vh; background: #e9e7e0; color: #55524a; font-size: 2vh }
.window-bar i { width: 1.5vh; height: 1.5vh; border-radius: 50%; background: #c9c6ba }
.window-bar span { margin-left: 1.2vh }
#viewport { flex: 1 }
`;

export function Window({ args }: WindowProps) {
  return (
    <div className="window-backdrop">
      <style>{style}</style>
      <div className="window">
        <div className="window-bar">
          <i /><i /><i />
          <span>{args.title}</span>
        </div>
        <div id="viewport" />
      </div>
    </div>
  );
}
