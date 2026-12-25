// SPDX-License-Identifier: AGPL-3.0-only

import { ProblemError } from '../../api/fetch';
import type { CandleImport, Problem } from '../../api/generated/wickframe';

/**
 * Uploads a file to import and returns its check. It uses XMLHttpRequest, not the generated
 * client's fetch, as only it reports upload progress, as the fraction sent.
 */
export function uploadImport(
  form: { file: File; instrument: string; tf: string; layout: string },
  onProgress: (sent: number) => void,
): Promise<CandleImport> {
  const body = new FormData();
  body.set('instrument', form.instrument);
  body.set('tf', form.tf);
  body.set('layout', form.layout);
  body.set('file', form.file);
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open('POST', '/api/v1/candle-imports');
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) onProgress(e.loaded / e.total);
    };
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) resolve(JSON.parse(xhr.responseText));
      else if (xhr.getResponseHeader('content-type')?.startsWith('application/problem+json'))
        reject(new ProblemError(JSON.parse(xhr.responseText) as Problem));
      else reject(new Error(`the upload failed: HTTP ${xhr.status}`));
    };
    xhr.onerror = () => reject(new Error('The server could not be reached'));
    xhr.send(body);
  });
}
