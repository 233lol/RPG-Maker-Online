// Synchronous XHR helper shared by the runtime main thread and the parallel
// worker virtual filesystem. Setting responseType="arraybuffer" on a
// synchronous XMLHttpRequest from a document is rejected by modern Chromium
// ("response type cannot be changed for synchronous requests made from a
// document"), so fall back to charset=x-user-defined and decode bytes from
// responseText (& 0xff) when arraybuffer mode is unavailable.

export interface SyncXhrResponse {
  status: number;
  bytes: Uint8Array | null;
  text: string;
  versionHeader: string | null;
}

export interface SyncXhrOptions {
  binary?: boolean;
  xhr?: any;
}

const emptyResponse = (): SyncXhrResponse => ({ status: 0, bytes: null, text: "", versionHeader: null });

function readVersionHeader(xhr: any): string | null {
  try {
    return typeof xhr.getResponseHeader === "function" ? xhr.getResponseHeader("X-RMO-Version") : null;
  } catch {
    return null;
  }
}

function bytesFromLatinText(raw: string): Uint8Array {
  const out = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i) & 0xff;
  return out;
}

export function syncXhrRequest(url: string, options: SyncXhrOptions = {}): SyncXhrResponse {
  const XHR = options.xhr ?? (typeof XMLHttpRequest !== "undefined" ? XMLHttpRequest : null);
  if (!XHR) return emptyResponse();
  try {
    if (options.binary) {
      const xhr = new XHR();
      xhr.open("GET", url, false);
      let mode = "arraybuffer";
      try {
        xhr.responseType = "arraybuffer";
      } catch {
        mode = "text";
      }
      if (mode === "arraybuffer") {
        xhr.send();
        const response = xhr.response;
        const bytes =
          response instanceof ArrayBuffer
            ? new Uint8Array(response)
            : response && response.buffer instanceof ArrayBuffer
              ? new Uint8Array(response.buffer, response.byteOffset || 0, response.byteLength || 0)
              : null;
        return { status: Number(xhr.status) || 0, bytes, text: "", versionHeader: readVersionHeader(xhr) };
      }
      const textXhr = new XHR();
      textXhr.open("GET", url, false);
      try {
        if (typeof textXhr.overrideMimeType === "function") {
          textXhr.overrideMimeType("text/plain; charset=x-user-defined");
        }
      } catch {
        /* ignore */
      }
      textXhr.send();
      const raw = typeof textXhr.responseText === "string" ? textXhr.responseText : "";
      const status = Number(textXhr.status) || 0;
      return {
        status,
        bytes: status >= 200 && status < 300 ? bytesFromLatinText(raw) : null,
        text: "",
        versionHeader: readVersionHeader(textXhr),
      };
    }
    const xhr = new XHR();
    xhr.open("GET", url, false);
    xhr.send();
    return {
      status: Number(xhr.status) || 0,
      bytes: null,
      text: typeof xhr.responseText === "string" ? xhr.responseText : "",
      versionHeader: readVersionHeader(xhr),
    };
  } catch {
    return emptyResponse();
  }
}
