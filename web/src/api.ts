export type Config = { local: boolean; maxSize: number; chunkSize: number };
export type Details = { name: string; size: number; preview: boolean; expires: string };
export type Share = { id: string; key: string };

const auth = (key: string) => ({ Authorization: 'Bearer ' + key });

async function checked(path: string, init?: RequestInit) {
  const response = await fetch(path, init);
  if (!response.ok) {
    if (response.status === 404) throw Error('This link has expired or been removed.');
    throw Error('The transfer failed. Please try again.');
  }
  return response;
}

export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  return (await checked(path, init)).json();
}

export const remove = ({ id, key }: Share) =>
  checked('/api/files/' + id, { method: 'DELETE', headers: auth(key) });

export async function upload(
  file: File,
  hours: number,
  chunkSize: number,
  signal: AbortSignal,
  onProgress: (bytes: number) => void,
) {
  const transfer = await request<Share>('/api/files', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name: file.name, size: file.size, hours }),
    signal,
  });
  const endpoint = '/api/files/' + transfer.id;
  const headers = auth(transfer.key);
  try {
    let part = 1;
    for (let offset = 0; offset < file.size; offset += chunkSize, part++) {
      const chunk = file.slice(offset, offset + chunkSize);
      for (let attempt = 0; ; attempt++) {
        try {
          const { url } = await request<{ url: string }>(endpoint + '/parts/' + part, {
            method: 'POST',
            headers,
            signal,
          });
          // Only the local storage route may receive the sender's management key.
          const response = await fetch(url, {
            method: 'PUT',
            headers: url.startsWith(endpoint + '/') ? headers : {},
            body: chunk,
            signal,
          });
          if (!response.ok) throw Error('Part upload failed. Try again.');
          break;
        } catch (error) {
          if (signal.aborted || attempt === 2) throw error;
          await new Promise((resolve) => setTimeout(resolve, 400 * (attempt + 1)));
        }
      }
      onProgress(offset + chunk.size);
    }
    await checked(endpoint + '/finish', { method: 'POST', headers, signal });
    return transfer;
  } catch (error) {
    remove(transfer).catch(() => {});
    throw error;
  }
}
