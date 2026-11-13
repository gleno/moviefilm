type SlideProps = { args: { title: string; subtitle?: string }; state: string };

const style = `
.slide { position: absolute; inset: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; background: #14213d; color: #fff; font-family: system-ui, sans-serif }
.slide h1 { margin: 0; font-size: 9vh; font-weight: 700; transition: transform 600ms ease }
.slide p { margin: 2vh 0 0; font-size: 4.5vh; color: #fca311; opacity: 0; transform: translateY(2vh); transition: opacity 600ms ease, transform 600ms ease }
.slide.detail h1 { transform: translateY(-2vh) }
.slide.detail p { opacity: 1; transform: none }
`;

export function Slide({ args, state }: SlideProps) {
  return (
    <div className={`slide ${state}`}>
      <style>{style}</style>
      <h1>{args.title}</h1>
      <p>{args.subtitle}</p>
    </div>
  );
}
