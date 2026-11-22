import React, { useEffect, useRef, useState } from 'react';
import { thumbnail } from '../cache/media';
import { cacheSession } from '../cache/session';
import { FileTypeBadge } from './design/ProductUI';

export default function CachedThumbnail({ file, className }) {
  const container = useRef(null);
  const epoch = cacheSession.epoch;
  const [url, setURL] = useState(null);
  useEffect(() => {
    setURL(null);
    let controller; let held; let visible = false;
    const load = async () => {
      if (!visible || document.visibilityState === 'hidden') return;
      controller?.abort(); controller = new AbortController();
      const current = controller;
      try {
        const value = await thumbnail(file.id, { signal: current.signal });
        if (!visible || current.signal.aborted) { value?.release(); return; }
        held?.release(); held = value; setURL(value?.url || null);
      } catch (error) { if (error.name !== 'AbortError') setURL(null); }
    };
    const observer = typeof IntersectionObserver === 'undefined' ? null : new IntersectionObserver(entries => {
      visible = entries[0]?.isIntersecting;
      if (visible) void load(); else controller?.abort();
    });
    if (observer) observer.observe(container.current); else { visible = true; void load(); }
    const interval = setInterval(load, 30000);
    window.addEventListener('focus', load); document.addEventListener('visibilitychange', load);
    return () => { visible = false; controller?.abort(); held?.release(); observer?.disconnect(); clearInterval(interval); window.removeEventListener('focus', load); document.removeEventListener('visibilitychange', load); };
  }, [file.id, file.content_generation, epoch]);
  return <span ref={container}>{url ? <img className={className} src={url} alt="" /> : <FileTypeBadge type={file.mime_type} />}</span>;
}
