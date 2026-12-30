// SPDX-License-Identifier: AGPL-3.0-only

// Test data written by the server's own Encrypt (internal/encshare): an empty file and 1 MiB + 1234 bytes
// where byte i is i % 251, both under the key in the -key.txt files.
import emptyBlob from './fixtures/empty.blob?url&inline'
import emptyKey from './fixtures/empty-key.txt?raw'
import multiBlob from './fixtures/multi.blob?url&inline'
import multiKey from './fixtures/multi-key.txt?raw'

const decode = (dataUrl: string) => Uint8Array.from(atob(dataUrl.slice(dataUrl.indexOf(',') + 1)), (c) => c.charCodeAt(0))

export const empty = () => ({ blob: decode(emptyBlob), key: emptyKey })
export const multi = () => ({ blob: decode(multiBlob), key: multiKey })
