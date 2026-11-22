import React from 'react';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { abortUpload, getUpload, listActiveUploads, uploadFile, waitForUpload } from '../services/drive';
import { TransferProvider, useTransfers } from './TransferContext';
import { uploadRequest } from '../services/uploadRequest';
import { broadcastMutation } from '../cache/repository';

jest.mock('../cache/repository', () => ({ broadcastMutation: jest.fn() }));

jest.mock('../services/uploadRequest', () => ({ uploadRequest: jest.fn() }));

jest.mock('./AuthContext', () => ({
  useAuth: () => ({ user: { id: 'user-1' }, ready: true }),
}));

jest.mock('../services/drive', () => ({
  abortUpload: jest.fn(() => Promise.resolve()),
  getUpload: jest.fn(),
  listActiveUploads: jest.fn(),
  uploadFile: jest.fn(),
  waitForUpload: jest.fn(),
}));

const Probe = () => {
  const { uploads, enqueueUploads, cancelUpload, pauseUpload, removeUpload } = useTransfers();
  return <div>
    <button type="button" onClick={() => enqueueUploads([new File(['data'], 'sample.txt', { type: 'text/plain' })], 'folder-1', '根目录')}>添加</button>
    <button type="button" onClick={() => enqueueUploads(Array.from({ length: 5 }, (_, i) => new File(['data'], `file-${i}.txt`)), 'folder-1', '根目录')}>添加五个</button>
    {uploads.map(task => <div key={task.id}><span data-error-code={task.errorCode} data-speed={task.speed}>{task.status}:{task.name}:{task.progress}</span><button type="button" onClick={() => cancelUpload(task.id)}>取消 {task.name}</button><button type="button" onClick={() => pauseUpload(task.id)}>暂停 {task.name}</button><button type="button" onClick={() => removeUpload(task.id)}>移除 {task.name}</button></div>)}
  </div>;
};

const renderTransfers = () => render(<TransferProvider><Probe /></TransferProvider>);

beforeEach(() => {
  localStorage.clear();
  jest.clearAllMocks();
  abortUpload.mockResolvedValue();
});

afterEach(() => jest.useRealTimers());

test('restores an active multipart session as interrupted after refresh', async () => {
  localStorage.setItem('bx-yunpan:uploads:user-1', JSON.stringify([{
    id: 'task-1',
    folderId: 'folder-1',
    destination: '根目录',
    name: 'resume.bin',
    size: 100,
    session: { id: 'upload-1' },
    createdAt: 1,
  }]));
  listActiveUploads.mockResolvedValue({ items: [{
    id: 'upload-1',
    status: 'uploading',
    folder_id: 'folder-1',
    filename: 'resume.bin',
    sha256: 'a'.repeat(64),
    size_bytes: 100,
    confirmed_parts: [{ part_number: 1, size_bytes: 50 }],
    created_at: new Date().toISOString(),
  }] });

  renderTransfers();

  expect(await screen.findByText('interrupted:resume.bin:50')).toBeInTheDocument();
});

test('keeps completed uploads visible but removes them from refresh storage', async () => {
  listActiveUploads.mockResolvedValue({ items: [] });
  uploadFile.mockResolvedValue({ instant: true, file: { id: 'file-1' } });
  renderTransfers();
  await waitFor(() => expect(listActiveUploads).toHaveBeenCalled());

  fireEvent.click(screen.getByRole('button', { name: '添加' }));

  expect(await screen.findByText('completed:sample.txt:100')).toBeInTheDocument();
  await waitFor(() => expect(localStorage.getItem('bx-yunpan:uploads:user-1')).toBeNull());
  expect(broadcastMutation).toHaveBeenCalledWith(expect.objectContaining({ userId: 'user-1', affectedScopes: [{ type: 'directory', resource_id: 'folder-1', revision: '' }] }));
});

test('treats an existing file as skipped instead of failed', async () => {
  listActiveUploads.mockResolvedValue({ items: [] });
  const error = new Error('网盘中已存在该文件，本次未重复上传');
  error.code = 'upload.file_exists';
  uploadFile.mockRejectedValue(error);
  renderTransfers();
  await waitFor(() => expect(listActiveUploads).toHaveBeenCalled());

  fireEvent.click(screen.getByRole('button', { name: '添加' }));

  expect(await screen.findByText('skipped:sample.txt:100')).toBeInTheDocument();
});

test('preserves the name-conflict reason for the transfer status', async () => {
  listActiveUploads.mockResolvedValue({ items: [] });
  const error = new Error('当前目录已存在同名文件，请重命名后上传');
  error.code = 'upload.name_conflict';
  uploadFile.mockRejectedValue(error);
  renderTransfers();
  await waitFor(() => expect(listActiveUploads).toHaveBeenCalled());

  fireEvent.click(screen.getByRole('button', { name: '添加' }));

  expect(await screen.findByText('skipped:sample.txt:0')).toHaveAttribute('data-error-code', 'upload.name_conflict');
});

test.each([false, true])('hydration preserves a newly queued upload (request fails: %s)', async fails => {
  let resolveList, rejectList;
  listActiveUploads.mockImplementationOnce(() => new Promise((resolve, reject) => { resolveList = resolve; rejectList = reject; }));
  uploadFile.mockImplementationOnce(() => new Promise(() => {}));
  renderTransfers();
  fireEvent.click(screen.getByRole('button', { name: '添加' }));
  expect(await screen.findByText('checking:sample.txt:0')).toBeInTheDocument();
  await act(async () => {
    if (fails) rejectList(new Error('offline'));
    else resolveList({ items: [] });
  });
  expect(screen.getByText('checking:sample.txt:0')).toBeInTheDocument();
});


test('background completion releases the transfer slot for the next queued file', async () => {
  listActiveUploads.mockResolvedValue({ items: [] });
  uploadFile.mockImplementation((file, folder, progress, control) => {
    control.onSession({ id: file.name, status: 'completing' });
    control.onBackground();
    return new Promise(() => {});
  });
  renderTransfers();
  await waitFor(() => expect(listActiveUploads).toHaveBeenCalled());
  fireEvent.click(screen.getByRole('button', { name: '添加五个' }));
  await waitFor(() => expect(uploadFile).toHaveBeenCalledTimes(5));
});

test('does not claim cancellation until the server accepts it', async () => {
  listActiveUploads.mockResolvedValue({ items: [] });
  let finishAbort;
  abortUpload.mockImplementationOnce(() => new Promise(resolve => { finishAbort = resolve; }));
  uploadFile.mockImplementation((file, folder, progress, control) => {
    control.onSession({ id: 'cancel-session', status: 'uploading' });
    return new Promise((resolve, reject) => control.signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError'))));
  });
  renderTransfers();
  await waitFor(() => expect(listActiveUploads).toHaveBeenCalled());
  fireEvent.click(screen.getByRole('button', { name: '添加', exact: true }));
  await screen.findByText('uploading:sample.txt:0');
  fireEvent.click(screen.getByRole('button', { name: '取消 sample.txt' }));
  await waitFor(() => expect(abortUpload).toHaveBeenCalledTimes(1));
  expect(screen.getByText('canceling:sample.txt:0')).toBeInTheDocument();
  await act(async () => finishAbort());
  expect(await screen.findByText('canceled:sample.txt:0')).toBeInTheDocument();
});

const startSpeedUpload = async () => {
  listActiveUploads.mockResolvedValue({ items: [] });
  let control;
  uploadFile.mockImplementation((file, folder, progress, value) => {
    control = value;
    control.onSession({ id: 'speed-session', status: 'uploading' });
    return new Promise(() => {});
  });
  renderTransfers();
  fireEvent.click(screen.getByRole('button', { name: '添加', exact: true }));
  const row = await screen.findByText('uploading:sample.txt:0');
  const emit = bytes => act(() => control.onBytes({ wireBytes: bytes, transferred: bytes }));
  emit(0);
  return { row, emit };
};

test('confirmation callbacks do not reset the displayed upload speed', async () => {
  jest.useFakeTimers();
  const { row, emit } = await startSpeedUpload();
  act(() => { jest.advanceTimersByTime(500); });
  emit(500);
  act(() => { jest.advanceTimersByTime(500); });
  const speed = row.getAttribute('data-speed');
  expect(Number(speed)).toBeGreaterThan(0);
  emit(500);
  expect(row).toHaveAttribute('data-speed', speed);
});

test('closely spaced part completions cannot create a one-millisecond speed spike', async () => {
  jest.useFakeTimers();
  const { row, emit } = await startSpeedUpload();
  act(() => { jest.advanceTimersByTime(1000); });
  emit(1024);
  emit(1024);
  act(() => { jest.advanceTimersByTime(1); });
  emit(2048);
  expect(Number(row.getAttribute('data-speed'))).toBeLessThan(5000);
});

test('a stalled upload clears its speed even without another progress callback', async () => {
  jest.useFakeTimers();
  const { row, emit } = await startSpeedUpload();
  act(() => { jest.advanceTimersByTime(500); });
  emit(500);
  act(() => { jest.advanceTimersByTime(500); });
  expect(Number(row.getAttribute('data-speed'))).toBeGreaterThan(0);
  act(() => { jest.advanceTimersByTime(3000); });
  expect(row).toHaveAttribute('data-speed', '0');
});

test('late progress while draining a pause does not restore the upload speed', async () => {
  jest.useFakeTimers();
  const { emit } = await startSpeedUpload();
  act(() => { jest.advanceTimersByTime(500); });
  emit(500);
  fireEvent.click(screen.getByRole('button', { name: '暂停 sample.txt' }));
  act(() => { jest.advanceTimersByTime(100); });
  emit(600);
  expect(screen.getByText('pausing:sample.txt:0')).toHaveAttribute('data-speed', '0');
});

test('restores a local session omitted from the active list and confirms its completion', async () => {
  const session = { id: 'finished-session', folder_id: 'folder-1', filename: 'finished.txt', size_bytes: 4, status: 'verifying' };
  localStorage.setItem('bx-yunpan:uploads:user-1', JSON.stringify([{ id: 'finished-task', name: 'finished.txt', size: 4, session }]));
  listActiveUploads.mockResolvedValue({ items: [] });
  getUpload.mockResolvedValue({ ...session, status: 'completed', completed_entry_id: 'finished-file', completed_cache_epoch: 'core', completed_directory_revision: '9' });
  renderTransfers();
  expect(await screen.findByText('completed:finished.txt:100')).toBeInTheDocument();
  expect(getUpload).toHaveBeenCalledWith(session.id, expect.any(Object));
  await waitFor(() => expect(localStorage.getItem('bx-yunpan:uploads:user-1')).toBeNull());
  expect(broadcastMutation).toHaveBeenCalledWith(expect.objectContaining({ userId: 'user-1', epoch: 'core', operationId: 'upload:finished-session', affectedScopes: [{ type: 'directory', resource_id: 'folder-1', revision: '9' }] }));
});

test('keeps local session evidence when its status cannot be read during restoration', async () => {
  const session = { id: 'missing-session', filename: 'missing.txt', size_bytes: 4, status: 'uploading' };
  localStorage.setItem('bx-yunpan:uploads:user-1', JSON.stringify([{ id: 'missing-task', name: 'missing.txt', size: 4, session, cancelRequested: true }]));
  listActiveUploads.mockResolvedValue({ items: [] });
  getUpload.mockRejectedValue(new Error('offline'));
  renderTransfers();
  expect(await screen.findByText('cancel_pending:missing.txt:0')).toBeInTheDocument();
  await waitFor(() => expect(JSON.parse(localStorage.getItem('bx-yunpan:uploads:user-1'))[0].session.id).toBe('missing-session'));
});

test('a failed verification cannot be removed while server completion is still possible', async () => {
  const session = { id: 'verifying-session', status: 'verifying' };
  listActiveUploads.mockResolvedValue({ items: [] });
  uploadFile.mockImplementation(async (file, folder, progress, control) => {
    control.onSession(session);
    throw new Error('offline');
  });
  abortUpload.mockRejectedValue(new Error('completion already started'));
  getUpload.mockResolvedValue(session);
  waitForUpload.mockImplementation(() => new Promise(() => {}));
  renderTransfers();
  fireEvent.click(screen.getByRole('button', { name: '添加', exact: true }));
  await screen.findByText('failed:sample.txt:0');
  fireEvent.click(screen.getByRole('button', { name: '移除 sample.txt' }));
  expect(await screen.findByText('verifying:sample.txt:99')).toBeInTheDocument();
  expect(abortUpload).toHaveBeenCalledWith(session.id, expect.any(Object));
});

test('persists uncertain upload creation and resolves it before removing the task', async () => {
  listActiveUploads.mockResolvedValue({ items: [] });
  const creation = { folder_id: 'folder-1', filename: 'sample.txt', size_bytes: 4, sha256: 'a'.repeat(64) };
  uploadFile.mockImplementation(async (file, folder, progress, control) => {
    control.creation = creation;
    throw new Error('response lost');
  });
  uploadRequest.mockResolvedValue({ mode: 'multipart', upload: { id: 'uncertain-session', status: 'uploading' } });
  renderTransfers();
  fireEvent.click(screen.getByRole('button', { name: '添加', exact: true }));
  await screen.findByText('failed:sample.txt:0');
  await waitFor(() => expect(JSON.parse(localStorage.getItem('bx-yunpan:uploads:user-1'))?.[0].creation).toEqual(creation));
  const stored = JSON.parse(localStorage.getItem('bx-yunpan:uploads:user-1'))[0];
  fireEvent.click(screen.getByRole('button', { name: '移除 sample.txt' }));
  await waitFor(() => expect(abortUpload).toHaveBeenCalledWith('uncertain-session', expect.any(Object)));
  expect(uploadRequest).toHaveBeenCalledWith('/api/v1/uploads', expect.objectContaining({
    method: 'POST', headers: { 'Idempotency-Key': stored.idempotencyKey }, body: JSON.stringify(creation),
  }), expect.any(Object));
  await waitFor(() => expect(screen.queryByText(/sample.txt:0/)).not.toBeInTheDocument());
});

test('retains a failed task when removal cannot confirm cancellation', async () => {
  listActiveUploads.mockResolvedValue({ items: [] });
  uploadFile.mockImplementation(async (file, folder, progress, control) => {
    control.onSession({ id: 'uncertain-session', status: 'uploading' });
    throw new Error('offline');
  });
  abortUpload.mockRejectedValue(new Error('offline'));
  getUpload.mockRejectedValue(new Error('offline'));
  renderTransfers();
  fireEvent.click(screen.getByRole('button', { name: '添加', exact: true }));
  await screen.findByText('failed:sample.txt:0');
  fireEvent.click(screen.getByRole('button', { name: '移除 sample.txt' }));
  expect(await screen.findByText('cancel_pending:sample.txt:0')).toBeInTheDocument();
});

test('continues server verification without a file when the active list is unavailable', async () => {
  const session = { id: 'background-session', filename: 'background.txt', size_bytes: 4, status: 'verifying' };
  localStorage.setItem('bx-yunpan:uploads:user-1', JSON.stringify([{ id: 'background-task', name: 'background.txt', size: 4, session }]));
  listActiveUploads.mockRejectedValue(new Error('offline'));
  waitForUpload.mockResolvedValue({ session: { ...session, status: 'completed' }, file: { id: 'background-file' } });
  renderTransfers();
  expect(await screen.findByText('completed:background.txt:100')).toBeInTheDocument();
  expect(waitForUpload).toHaveBeenCalledWith(session, expect.any(Function), expect.any(Object));
  expect(uploadFile).not.toHaveBeenCalled();
});
