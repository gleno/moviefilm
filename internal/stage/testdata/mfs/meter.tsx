import { useEffect, useRef } from "react";

type MeterProps = { args: { slow?: boolean }; state: string };

const cells = 12;
const slowDrawRounds = 3_000_000;
const styles = `
.meter { position: absolute; inset: 0; background: #808080; overflow: hidden }
.meter-strip { position: absolute; left: 10px; top: 10px; display: flex; gap: 10px }
.meter-strip i { display: block; width: 40px; height: 40px; background: #000 }
.meter-strip i.on { background: #fff }
.meter-track { position: absolute; left: 0; top: 100px; width: 640px; height: 40px; background: #fff }
.meter-box { position: absolute; left: 0; top: 0; width: 40px; height: 40px; background: #000; animation: meter-slide 2s linear both }
.meter-lamp { position: absolute; left: 10px; top: 200px; width: 40px; height: 40px; background: #000 }
.meter-lamp.on { background: #fff }
@keyframes meter-slide { from { transform: translateX(0) } to { transform: translateX(600px) } }
`;

function drawSlowly(): number {
  let total = 0;
  for (let round = 0; round < slowDrawRounds; round++) total += Math.sin(round);
  return total;
}

export function Meter({ args }: MeterProps) {
  const stripRef = useRef<HTMLDivElement>(null);
  const lampRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let start: number | null = null;
    let frame = requestAnimationFrame(function tick(now: number) {
      if (start === null) start = now;
      if (args.slow) drawSlowly();
      const reading = Math.round((now - start) * 0.24);
      const strip = stripRef.current;
      if (strip) for (let index = 0; index < cells; index++) strip.children[index].className = (reading >> index) & 1 ? "on" : "";
      frame = requestAnimationFrame(tick);
    });
    const lamp = setTimeout(() => lampRef.current?.classList.add("on"), 500);
    return () => {
      cancelAnimationFrame(frame);
      clearTimeout(lamp);
    };
  }, []);

  return (
    <div className="meter">
      <style>{styles}</style>
      <div className="meter-strip" ref={stripRef}>
        {Array.from({ length: cells }, (_, index) => (
          <i key={index} />
        ))}
      </div>
      <div className="meter-track">
        <div className="meter-box" />
      </div>
      <div className="meter-lamp" ref={lampRef} />
    </div>
  );
}
