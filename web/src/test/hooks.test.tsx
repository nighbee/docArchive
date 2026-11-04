// Hooks: useEtag (ETag store accessor + conflict flag) and useUpload's validateFile / sha256Hex helpers.
import { describe, it, expect } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { useEtag } from '../hooks/useEtag';
import { setEtag } from '../api/client';
import { sha256Hex, validateFile } from '../hooks/useUpload';

describe('useEtag', () => {
  it('returns no etag when there is no resource url', () => {
    const { result } = renderHook(() => useEtag(null));
    expect(result.current.etag).toBeUndefined();
  });

  it('returns no etag for a resource that was never fetched', () => {
    const { result } = renderHook(() => useEtag('/api/v1/never-fetched'));
    expect(result.current.etag).toBeUndefined();
  });

  it('returns the etag stored for the resource url', () => {
    setEtag('/api/v1/documents/d1/extraction', '"extr-9"');
    const { result } = renderHook(() => useEtag('/api/v1/documents/d1/extraction'));
    expect(result.current.etag).toBe('"extr-9"');
  });

  it('starts without a conflict and setConflict toggles the flag', () => {
    const { result } = renderHook(() => useEtag('/api/v1/x'));
    expect(result.current.conflict).toBe(false);
    act(() => result.current.setConflict(true));
    expect(result.current.conflict).toBe(true);
    act(() => result.current.setConflict(false));
    expect(result.current.conflict).toBe(false);
  });
});

function fileOf(type: string, size = 10): File {
  const f = new File(['x'], 'f.bin', { type });
  Object.defineProperty(f, 'size', { value: size });
  return f;
}

describe('validateFile', () => {
  it('accepts PDF, JPEG, PNG and TIFF files', () => {
    for (const type of ['application/pdf', 'image/jpeg', 'image/png', 'image/tiff']) {
      expect(validateFile(fileOf(type))).toBeNull();
    }
  });

  it('rejects other MIME types with bad_type', () => {
    expect(validateFile(fileOf('image/gif'))).toBe('bad_type');
    expect(validateFile(fileOf('application/zip'))).toBe('bad_type');
  });

  it('rejects files above 200 MB with too_large, accepting exactly 200 MB', () => {
    const limit = 200 * 1024 * 1024;
    expect(validateFile(fileOf('application/pdf', limit))).toBeNull();
    expect(validateFile(fileOf('application/pdf', limit + 1))).toBe('too_large');
  });
});

describe('sha256Hex', () => {
  it('returns the lowercase hex SHA-256 digest of the file contents', async () => {
    const file = new File(['abc'], 'abc.txt', { type: 'text/plain' });
    await expect(sha256Hex(file)).resolves.toBe('ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad');
  });
});
