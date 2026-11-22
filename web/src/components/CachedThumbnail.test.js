import { act, render, screen } from '@testing-library/react';
import CachedThumbnail from './CachedThumbnail';
import { thumbnail } from '../cache/media';

jest.mock('../cache/media', () => ({ thumbnail: jest.fn() }));
const file = { id: 'image', mime_type: 'image/png', content_generation: '1' };
beforeEach(() => thumbnail.mockReset());

test('a new content generation releases and hides the previous thumbnail while validating', async () => {
  const previous = { url: 'blob:previous', release: jest.fn() };
  let finish;
  thumbnail.mockResolvedValueOnce(previous).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  const view = render(<CachedThumbnail file={file} />);
  expect(await screen.findByAltText('')).toHaveAttribute('src', previous.url);
  view.rerender(<CachedThumbnail file={{ ...file, content_generation: '2' }} />);
  expect(screen.queryByAltText('')).not.toBeInTheDocument();
  expect(previous.release).toHaveBeenCalledTimes(1);
  const current = { url: 'blob:current', release: jest.fn() };
  await act(async () => finish(current));
  expect(screen.getByAltText('')).toHaveAttribute('src', current.url);
  view.unmount(); expect(current.release).toHaveBeenCalledTimes(1);
});

test('a late thumbnail for an abandoned generation is released without being displayed', async () => {
  let finish;
  thumbnail.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; })).mockResolvedValueOnce(null);
  const view = render(<CachedThumbnail file={file} />);
  view.rerender(<CachedThumbnail file={{ ...file, content_generation: '2' }} />);
  const old = { url: 'blob:abandoned', release: jest.fn() };
  await act(async () => finish(old));
  expect(old.release).toHaveBeenCalledTimes(1);
  expect(screen.queryByAltText('')).not.toBeInTheDocument();
});

test('loads a page thumbnail without waiting for visibility and never refreshes on a timer or focus', async () => {
  jest.useFakeTimers();
  const originalObserver = global.IntersectionObserver;
  global.IntersectionObserver = jest.fn(() => ({ observe: jest.fn(), disconnect: jest.fn() }));
  thumbnail.mockResolvedValue(null);
  const view = render(<CachedThumbnail file={file} />);
  try {
    expect(thumbnail).toHaveBeenCalledTimes(1);
    expect(global.IntersectionObserver).not.toHaveBeenCalled();
    await act(async () => {
      jest.advanceTimersByTime(60000);
      window.dispatchEvent(new Event('focus'));
      document.dispatchEvent(new Event('visibilitychange'));
    });
    expect(thumbnail).toHaveBeenCalledTimes(1);
  } finally { view.unmount(); global.IntersectionObserver = originalObserver; jest.useRealTimers(); }
});
