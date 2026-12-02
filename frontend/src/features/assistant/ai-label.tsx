// AiLabel marks assistant output as AI-generated (AI-8.4), as the design's violet pill.
export function AiLabel() {
  return (
    <span className="inline-flex items-center rounded-rs-pill bg-rs-violet-soft px-2 py-px text-rs-tiny font-bold text-rs-violet">
      AI-generated
    </span>
  );
}
