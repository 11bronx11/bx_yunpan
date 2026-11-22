import React, { useEffect, useState } from 'react';
import { thumbnail } from '../cache/media';
import { cacheSession } from '../cache/session';
import { FileTypeBadge } from './design/ProductUI';

export default function CachedThumbnail({ file, className }) {
  const epoch = cacheSession.epoch;
  const [url, setURL] = useState(null);
  useEffect(() => {
    setURL(null);
    const controller = new AbortController();
    let held;
    thumbnail(file.id, { signal: controller.signal }).then(value => {
      if (controller.signal.aborted) { value?.release(); return; }
      held = value; setURL(value?.url || null);
    }).catch(error => { if (error.name !== 'AbortError') setURL(null); });
    return () => { controller.abort(); held?.release(); };
  }, [file.id, file.object_id, file.content_generation, file.node_version, file.version, file.name, epoch]);
  return <span>{url ? <img className={className} src={url} alt="" /> : <FileTypeBadge type={file.mime_type} />}</span>;
}
