import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { App, Button, Dropdown, Grid, Modal, Space, Table, Tooltip, Upload } from 'antd';
import Input from '../components/IMEInput';
import { DeleteOutlined, DownOutlined, DownloadOutlined, EditOutlined, FolderAddOutlined, FolderOpenOutlined, FolderOutlined, ImportOutlined, LeftOutlined, LinkOutlined, MoreOutlined, ReloadOutlined, RightOutlined, RobotOutlined, UploadOutlined } from '@ant-design/icons';
import { useNavigate, useSearchParams } from 'react-router-dom';
import CachedThumbnail from '../components/CachedThumbnail';
import { directories } from '../cache/directories';
import { subscribeScope } from '../cache/repository';
import { getFileStatuses } from '../services/ai';
import { cacheSession } from '../cache/session';
import { useAuth } from '../contexts/AuthContext';
import { useTransfers } from '../contexts/TransferContext';
import { createFolder, deleteFile, deleteFolder, getBreadcrumb, getChildren, getDownloadURL, getPreview, getRoot, renameFile } from '../services/drive';
import ShareModal from '../components/ShareModal';
import ImportShareModal from '../components/ImportShareModal';
import { FileTypeBadge, fileTypeLabel, GraphicEmpty, PageHeader, ProductPage, StatusTag } from '../components/design/ProductUI';
import MoveFileModal from '../components/MoveFileModal';
import AIIndexModal from '../components/AIIndexModal';
import FileSummaryModal from '../components/FileSummaryModal';
import { supportsAISummary } from '../utils/fileCapabilities';
import { startDownload } from '../utils/download';
import styled from '@emotion/styled';

const Workspace = styled.div`display: grid; min-width: 0; gap: 16px;`;
const ActionGroup = styled.div`
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
  justify-content: flex-end;
  @media (min-width: 621px) { transform: translateY(3px); }
`;
const RowActions = styled.div`
  display: flex;
  gap: 4px;
  align-items: center;
  justify-content: flex-end;
  opacity: 0;
  visibility: hidden;
  pointer-events: none;
  transform: translateX(4px);
  transition: opacity var(--transition-fast), transform var(--transition-fast), visibility var(--transition-fast);

  .ant-table-row:hover &,
  .ant-table-row:focus &,
  .ant-table-row:focus-within & {
    opacity: 1;
    visibility: visible;
    pointer-events: auto;
    transform: translateX(0);
  }
`;
const FolderActions = styled(RowActions)`padding-right: var(--space-sm);`;
const DirectoryRow = styled.nav`display: flex; min-width: 0; gap: 12px; align-items: center; padding: 2px 0 4px;`;
const FolderRow = styled.ol`display: flex; min-width: 0; gap: 6px; align-items: center; margin: 0; padding: 0; overflow-x: auto; list-style: none; scrollbar-width: thin;`;
const FolderCrumb = styled.button`display: inline-flex; gap: 7px; align-items: center; min-height: 38px; padding: 0 11px; border: 1px solid var(--divider); border-radius: var(--radius-pill); color: var(--ink); background: var(--white); cursor: pointer; white-space: nowrap; &:hover { border-color: var(--ink); background: var(--surface-hover); } &[aria-current="page"] { border-color: var(--ink); background: var(--surface-soft); font-weight: 600; }`;
const CrumbSeparator = styled(RightOutlined)`flex: 0 0 auto; color: var(--text-tertiary); font-size: 10px;`;
const Thumb = styled(CachedThumbnail)`display: block; width: 42px; height: 42px; border: 1px solid var(--divider); border-radius: 10px; object-fit: cover; background: var(--paper);`;
const NameCell = styled(Space)`min-width: 0; max-width: 100%; .ant-space-item:last-child { min-width: 0; }`;
const FileName = styled.strong`display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;`;
const NameColumnTitle = styled.span`padding-inline-start: 4px;`;
// Align these headings with the dot inside a tag: 1px border + 9px padding.
const TagColumnTitle = styled.span`padding-inline-start: 10px;`;
const PreviewShell = styled.div`
  display: grid;
  min-height: 280px;
  max-height: 74vh;
  place-items: center;
  overflow: auto;
  border: 1px solid var(--divider);
  border-radius: var(--radius-control);
  background: var(--surface-soft);

  img { display: block; max-width: 100%; max-height: 70vh; object-fit: contain; }
`;
const { useBreakpoint } = Grid;

const formatSize = bytes => {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
  return `${(bytes / 1024 / 1024 / 1024).toFixed(2)} GB`;
};

const aiStatusMeta = {
  missing: { label: '未建立', tone: undefined },
  pending: { label: '正在构建', tone: 'blue' },
  processing: { label: '正在构建', tone: 'blue' },
  indexed: { label: '已索引', tone: 'mint' },
  failed: { label: '构建失败', tone: 'coral' },
  unsupported: { label: '构建失败', tone: 'coral' },
};

const Drive = () => {
  const { message, modal } = App.useApp();
  const { logout } = useAuth();
  const { enqueueUploads } = useTransfers();
  const navigate = useNavigate();
  const [route, setRoute] = useSearchParams();
  const routeFolder = route.get('folder');
  const routeRef = useRef(routeFolder); routeRef.current = routeFolder;
  const activeFolder = useRef(null);
  const displayed = useRef(null);
  const screens = useBreakpoint();
  const compactActions = !screens.lg;
  const [root, setRoot] = useState(null);
  const rootNode = useRef(null);
  const [folder, setFolder] = useState(null);
  const [items, setItems] = useState([]);
  const statusKey = items.filter(item => item.type === 'file').map(item => item.id).join('|');
  const [crumbs, setCrumbs] = useState([]);
  const [page, setPage] = useState({ has_more: false, next_cursor: '' });
  const visibleView = useRef(null);
  visibleView.current = { folder, items, crumbs, page };
  const [loading, setLoading] = useState(false);
  const [checking, setChecking] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [loadError, setLoadError] = useState('');
  const rootRequest = useRef(null);
  const folderRequest = useRef(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [folderName, setFolderName] = useState('');
  const [creatingFolder, setCreatingFolder] = useState(false);
  const [renameTarget, setRenameTarget] = useState(null);
  const [renameName, setRenameName] = useState('');
  const [renaming, setRenaming] = useState(false);
  const [moveTarget, setMoveTarget] = useState(null);
  const [imagePreview, setImagePreview] = useState(null);
  const [shareOpen, setShareOpen] = useState(false);
  const [shareTarget, setShareTarget] = useState(null);
  const [aiTarget, setAITarget] = useState(null);
  const [summaryTarget, setSummaryTarget] = useState(null);

  const loadFolder = useCallback(async function fetchFolder(folderId, cursor = '') {
    const previous = visibleView.current;
    const previousDisplayed = displayed.current;
    activeFolder.current = folderId;
    if (!cursor && cacheSession.userId && routeRef.current !== folderId) setRoute({ folder: folderId });
    folderRequest.current?.abort();
    const controller = new AbortController();
    folderRequest.current = controller;
    const { signal } = controller;
    setLoading(!cursor);
    setLoadingMore(Boolean(cursor));
    setLoadError('');
    try {
      const [children, breadcrumb] = await Promise.all([
        getChildren(folderId, { cursor, limit: 50, signal, onStored: stored => {
          if (!signal.aborted && !cursor) {
            const same = displayed.current?.folderId === folderId && stored.snapshot?.children_revision && displayed.current?.revision === stored.snapshot.children_revision && displayed.current?.epoch === stored.snapshot.epoch;
            setFolder(folderId);
            if (!same) {
              setItems(stored.items || []); setPage(stored.page || { has_more: false, next_cursor: '' });
              displayed.current = { folderId, epoch: stored.snapshot?.epoch, revision: stored.snapshot?.children_revision };
            }
            setChecking(true);
          }
        } }),
        cursor ? Promise.resolve(null) : getBreadcrumb(folderId, { signal, onStored: stored => { if (!signal.aborted) setCrumbs(stored.items || []); } }),
      ]);
      if (signal.aborted) return;
      setFolder(folderId);
      const same = displayed.current?.folderId === folderId && children.snapshot?.children_revision && displayed.current?.revision === children.snapshot.children_revision && displayed.current?.epoch === children.snapshot.epoch;
      setItems(current => cursor ? [...new Map([...current, ...(children.items || [])].map(item => [item.id, item])).values()] : same ? current : children.items || []);
      if (cursor || !same) setPage(children.page || { has_more: false, next_cursor: '' });
      displayed.current = { folderId, epoch: children.snapshot?.epoch, revision: children.snapshot?.children_revision };
      if (breadcrumb) {
        setCrumbs(breadcrumb.items || []);
      }
      setLoading(false);
      setLoadingMore(false);
    } catch (error) {
      if (signal.aborted || error.name === 'AbortError') return;
      if (error.code === 'drive.cursor_stale' && cursor) {
        message.info('目录内容已变化，已重新加载');
        return fetchFolder(folderId);
      }
      if (error.status === 403 || error.status === 404) {
        if (previous?.folder && previous.folder !== folderId) {
          setFolder(previous.folder); setItems(previous.items); setCrumbs(previous.crumbs); setPage(previous.page);
          displayed.current = previousDisplayed;
          activeFolder.current = previous.folder;
          if (cacheSession.userId) setRoute({ folder: previous.folder });
        } else {
          setItems([]); setPage({ has_more: false, next_cursor: '' }); displayed.current = null;
          setCrumbs(rootNode.current ? [rootNode.current] : []); setFolder(null);
        }
      }
      if (error.status === 401) logout();
      else {
        const text = error.message || (error.code === 'drive.not_found' ? '文件或目录不存在，可能已被删除' : '目录加载失败');
        setLoadError(text);
        message.error({ key: 'drive-load-error', content: text });
      }
    } finally {
      if (!signal.aborted) {
        setLoading(false);
        setLoadingMore(false); setChecking(false);
      }
    }
  }, [logout, message, setRoute]);

  const openRoot = useCallback(() => {
    rootRequest.current?.abort();
    const controller = new AbortController();
    rootRequest.current = controller;
    setLoadError('');
    let opened = false; let openedEpoch;
    const showRoot = (value, confirmed = false) => {
      if (controller.signal.aborted) return;
      rootNode.current = value; setRoot(value);
      if (!opened || (confirmed && openedEpoch !== cacheSession.epoch)) { opened = true; openedEpoch = cacheSession.epoch; return loadFolder(routeRef.current || value.id); }
    };
    getRoot({ signal: controller.signal, onStored: showRoot }).then(value => showRoot(value, true)).catch(error => {
      if (!controller.signal.aborted && error.name !== 'AbortError') {
        const text = error.message || '网盘加载失败';
        setLoadError(text);
        message.error({ key: 'drive-load-error', content: text });
      }
    });
  }, [loadFolder, message]);
  useEffect(() => {
    openRoot();
    return () => { rootRequest.current?.abort(); folderRequest.current?.abort(); };
  }, [openRoot]);
  useEffect(() => () => message.destroy('drive-load-error'), [message]);
  useEffect(() => { if (routeFolder && activeFolder.current && activeFolder.current !== routeFolder) void loadFolder(routeFolder); }, [routeFolder, loadFolder]);
  useEffect(() => {
    if (!folder || !cacheSession.userId) return undefined;
    let active = true; let scheduled = false;
    const refresh = () => {
      if (scheduled || document.visibilityState === 'hidden') return;
      scheduled = true;
      // A folder mutation can invalidate both the list and its path at once.
      // Coalesce the two notifications before starting a replacement request.
      Promise.resolve().then(() => { scheduled = false; if (active) void loadFolder(folder); });
    };
    const unsubscribe = directories.subscribe(folder, refresh);
    const unsubscribeTree = subscribeScope('tree', cacheSession.userId, refresh);
    const timer = setInterval(refresh, 30000);
    window.addEventListener('focus', refresh); window.addEventListener('online', refresh);
    document.addEventListener('visibilitychange', refresh);
    return () => { active = false; unsubscribe(); unsubscribeTree(); clearInterval(timer); window.removeEventListener('focus', refresh); window.removeEventListener('online', refresh); document.removeEventListener('visibilitychange', refresh); };
  }, [folder, loadFolder]);
  useEffect(() => {
    if (!cacheSession.userId || !statusKey) return undefined;
    const controller = new AbortController(); const visible = new Set();
    let timer; let active = true; let running = false;
    const schedule = delay => { clearTimeout(timer); if (active) timer = setTimeout(refresh, delay); };
    const refresh = async () => {
      if (!active || running) return;
      if (document.visibilityState === 'hidden' || !visible.size) { schedule(30000); return; }
      running = true; let terminal = true;
      try {
        const ids = [...visible]; const statuses = new Map();
        for (let offset = 0; offset < ids.length; offset += 100) {
          const response = await getFileStatuses(ids.slice(offset, offset + 100), { signal: controller.signal });
          for (const value of response.items) { statuses.set(value.file_id, value.status); terminal = terminal && ['indexed', 'failed', 'unsupported'].includes(value.status); }
        }
        if (active) setItems(current => current.map(item => statuses.has(item.id) ? { ...item, ai_status: statuses.get(item.id) } : item));
      } catch { terminal = true; /* AI failure leaves directory navigation usable. */ }
      finally { running = false; schedule(terminal ? 30000 : 5000); }
    };
    const observer = typeof IntersectionObserver === 'undefined' ? null : new IntersectionObserver(rows => {
      rows.forEach(row => { const id = row.target.dataset.cacheEntry; if (row.isIntersecting) visible.add(id); else visible.delete(id); }); schedule(16);
    });
    if (observer) document.querySelectorAll('[data-cache-entry]').forEach(row => observer.observe(row));
    else statusKey.split('|').forEach(id => visible.add(id));
    schedule(16); window.addEventListener('focus', refresh); window.addEventListener('online', refresh);
    return () => { active = false; controller.abort(); observer?.disconnect(); clearTimeout(timer); window.removeEventListener('focus', refresh); window.removeEventListener('online', refresh); };
  }, [folder, statusKey]);



  const folders = useMemo(() => items.filter(item => item.type === 'folder'), [items]);
  const files = useMemo(() => items.filter(item => item.type === 'file'), [items]);
  const parentFolder = crumbs.length > 1 ? crumbs[crumbs.length - 2] : null;

  const handleCreate = async () => {
    if (creatingFolder || !folderName.trim()) return;
    setCreatingFolder(true);
    try {
      await createFolder(folder, folderName.trim());
      setFolderName(''); setCreateOpen(false); await loadFolder(folder); message.success('目录已创建');
    } catch (error) {
      message.error(error.message || '目录创建失败');
    } finally {
      setCreatingFolder(false);
    }
  };

  const handleUpload = (file, fileList) => {
    if (file.uid !== fileList[0]?.uid) return false;
    const destination = crumbs.map(item => item.name === '/' ? '根目录' : item.name).join(' / ');
    const result = enqueueUploads(fileList, folder, destination);
    if (result.rejected > 0) message.warning(`单次最多上传 10 个文件，已忽略 ${result.rejected} 个`);
    else message.success(`已加入 ${result.accepted} 个上传任务`);
    navigate('/transfers');
    return false;
  };

  const handleDownload = async file => {
    try {
      const value = await getDownloadURL(file.id);
      startDownload(value.url, file.name);
    } catch (error) {
      message.error(error.message || '下载地址获取失败');
    }
  };
  const handleDelete = file => modal.confirm({
    title: `删除 ${file.name}?`,
    content: '删除后将从当前网盘中移除。',
    okText: '删除',
    cancelText: '取消',
    okButtonProps: { danger: true },
    onOk: async () => {
      try { await deleteFile(file.id, file.version); await loadFolder(folder); message.success('文件已删除'); }
      catch (error) { message.error(error.message || '文件删除失败'); }
    },
  });
  const handleDeleteFolder = item => modal.confirm({
    title: `删除目录 ${item.name}?`,
    content: '只有完全空的目录才能删除。',
    okText: '删除',
    cancelText: '取消',
    okButtonProps: { danger: true },
    onOk: async () => {
      try { await deleteFolder(item.id, item.version); await loadFolder(folder); message.success('目录已删除'); }
      catch (error) { message.error(error.message || '目录删除失败'); }
    },
  });
  const openRename = file => { setRenameTarget(file); setRenameName(file.name); };
  const handleRename = async () => {
    const name = renameName.trim();
    if (renaming || !renameTarget || !name) return;
    if (name === renameTarget.name) { setRenameTarget(null); return; }
    setRenaming(true);
    try {
      await renameFile(renameTarget.id, renameTarget.version, name);
      setRenameTarget(null); await loadFolder(folder); message.success('文件已重命名');
    } catch (error) {
      message.error(error.message || '文件重命名失败');
    } finally {
      setRenaming(false);
    }
  };
  const handleMoved = async destination => {
    setMoveTarget(null);
    await loadFolder(folder);
    message.success(`已移动到 ${destination}`);
  };
  const openImagePreview = async file => {
    if (!file.mime_type?.startsWith('image/')) return;
    try {
      const preview = await getPreview(file.id);
      if (preview.kind !== 'image' || !preview.url) {
        message.info('图片暂时无法预览，可稍后重试或下载查看');
        return;
      }
      setImagePreview({ name: file.name, url: preview.url });
    } catch (error) {
      message.error(error.message || '图片预览加载失败');
    }
  };
  const handleShare = file => setShareTarget(file);
  const openShareImport = () => setShareOpen(true);


  const handleAIStatusChange = useCallback((fileId, status) => {
    setItems(current => current.map(item => item.id === fileId ? { ...item, ai_status: status || undefined } : item));
  }, []);

  const runFileAction = (file, key) => {
    if (key === 'download') handleDownload(file);
    if (key === 'delete') handleDelete(file);
    if (key === 'share') handleShare(file);
    if (key === 'move') setMoveTarget(file);
    if (key === 'rename') openRename(file);
    if (key === 'ai') setAITarget(file);
  };

  const compactFileMenu = file => ({
    items: [
      { key: 'download', icon: <DownloadOutlined />, label: '下载' },
      { key: 'delete', icon: <DeleteOutlined />, label: '删除', danger: true },
      { key: 'share', icon: <LinkOutlined />, label: '分享' },
      { key: 'ai', icon: <RobotOutlined />, label: 'AI 索引' },
      { key: 'move', icon: <FolderOpenOutlined />, label: '移动到' },
      { key: 'rename', icon: <EditOutlined />, label: '重命名' },
    ],
    onClick: ({ key, domEvent }) => { domEvent.stopPropagation(); runFileAction(file, key); },
  });

  const compactFolderMenu = item => ({
    items: [{ key: 'delete', icon: <DeleteOutlined />, label: '删除目录', danger: true }],
    onClick: ({ key, domEvent }) => { domEvent.stopPropagation(); if (key === 'delete') handleDeleteFolder(item); },
  });

  const moreFileMenu = file => ({
    items: [
      { key: 'ai', icon: <RobotOutlined />, label: 'AI 索引' },
      { key: 'move', icon: <FolderOpenOutlined />, label: '移动到' },
      { key: 'rename', icon: <EditOutlined />, label: '重命名' },
    ],
    onClick: ({ key }) => runFileAction(file, key),
  });

  const columns = [
    { title: <NameColumnTitle>名称</NameColumnTitle>, key: 'name', render: (_, item) => <NameCell>{item.type === 'file' && item.mime_type?.startsWith('image/') && cacheSession.userId ? <Thumb file={item} /> : <FileTypeBadge type={item.type === 'folder' ? 'folder' : item.mime_type} />}<FileName title={item.name}>{item.name}</FileName></NameCell> },
    { title: <TagColumnTitle>类型</TagColumnTitle>, key: 'type', width: 110, responsive: ['md'], render: (_, item) => <StatusTag tone={item.type === 'folder' ? 'blue' : undefined}>{fileTypeLabel(item.type === 'folder' ? 'folder' : item.mime_type)}</StatusTag> },
    { title: '大小', key: 'size', width: 120, responsive: ['md'], render: (_, item) => item.type === 'folder' ? '-' : formatSize(item.size_bytes) },
    { title: <TagColumnTitle>索引</TagColumnTitle>, key: 'ai', width: 110, responsive: ['lg'], render: (_, item) => {
      if (item.type === 'folder') return null;
      const meta = aiStatusMeta[item.ai_status || 'missing'];
      return <StatusTag tone={meta?.tone}>{meta?.label || '状态待确认'}</StatusTag>;
    } },
    { title: '', key: 'action', width: compactActions ? 68 : 210, render: (_, item) => item.type === 'folder'
      ? compactActions
        ? <Dropdown menu={compactFolderMenu(item)} trigger={['click']}><Button aria-label={`管理目录 ${item.name}`} icon={<MoreOutlined />} onClick={event => event.stopPropagation()} /></Dropdown>
        : <FolderActions aria-label={`${item.name} 目录操作`} onClick={event => event.stopPropagation()}><Tooltip title="删除目录"><Button aria-label={`删除目录 ${item.name}`} danger icon={<DeleteOutlined />} onClick={() => handleDeleteFolder(item)} /></Tooltip></FolderActions>
      : compactActions
        ? <Dropdown menu={compactFileMenu(item)} trigger={['click']}><Button aria-label={`管理 ${item.name}`} icon={<MoreOutlined />} onClick={event => event.stopPropagation()} /></Dropdown>
        : <RowActions aria-label={`${item.name} 文件操作`} onClick={event => event.stopPropagation()}><Tooltip title="下载"><Button aria-label={`下载 ${item.name}`} icon={<DownloadOutlined />} onClick={() => handleDownload(item)} /></Tooltip><Tooltip title="删除"><Button aria-label={`删除 ${item.name}`} danger icon={<DeleteOutlined />} onClick={() => handleDelete(item)} /></Tooltip><Tooltip title="分享"><Button aria-label={`分享 ${item.name}`} icon={<LinkOutlined />} onClick={() => handleShare(item)} /></Tooltip><Dropdown menu={moreFileMenu(item)} trigger={['click']}><Tooltip title="更多"><Button aria-label={`更多操作 ${item.name}`} icon={<MoreOutlined />} /></Tooltip></Dropdown></RowActions> },
  ];

  const rowInteraction = item => {
    if (item.type === 'folder') return {
      tabIndex: 0,
      'aria-label': `进入目录 ${item.name}`,
      onClick: () => loadFolder(item.id),
      onKeyDown: event => {
        if (event.target !== event.currentTarget) return;
        if (event.key !== 'Enter' && event.key !== ' ') return;
        event.preventDefault();
        loadFolder(item.id);
      },
      style: { cursor: 'pointer' },
    };
    if (item.mime_type?.startsWith('image/')) return {
      tabIndex: 0,
      'aria-label': `预览图片 ${item.name}`,
      onClick: () => openImagePreview(item),
      onKeyDown: event => {
        if (event.target !== event.currentTarget) return;
        if (event.key !== 'Enter' && event.key !== ' ') return;
        event.preventDefault();
        openImagePreview(item);
      },
      style: { cursor: 'pointer' },
    };
    if (supportsAISummary(item)) return {
      tabIndex: 0,
      'aria-label': `查看 AI 摘要 ${item.name}`,
      onClick: () => setSummaryTarget(item),
      onKeyDown: event => {
        if (event.target !== event.currentTarget) return;
        if (event.key !== 'Enter' && event.key !== ' ') return;
        event.preventDefault();
        setSummaryTarget(item);
      },
      style: { cursor: 'pointer' },
    };
    return { tabIndex: 0, 'aria-label': `文件 ${item.name}` };
  };

  if (!root || !folder) return <ProductPage><GraphicEmpty title={loadError ? '暂未加载文件' : '正在打开你的云盘'} description={loadError ? undefined : '目录与对象索引加载中。'} action={loadError && <Space>{root && <Button onClick={() => loadFolder(root.id)}>返回根目录</Button>}<Button icon={<ReloadOutlined />} onClick={openRoot}>重新加载</Button></Space>} /></ProductPage>;
  return <ProductPage accent="var(--lime)"><Workspace>
    <PageHeader title="我的云盘" action={<ActionGroup><Button icon={<ImportOutlined />} onClick={openShareImport}>导入分享</Button><Button icon={<FolderAddOutlined />} onClick={() => setCreateOpen(true)}>新建目录</Button><Upload multiple showUploadList={false} beforeUpload={handleUpload}><Button type="primary" icon={<UploadOutlined />}>上传文件</Button></Upload></ActionGroup>} />
    {checking && <span role="status">正在确认目录内容</span>}
    {loadError && <span role="status">显示上次保存的目录内容，联网后重新确认</span>}
    <DirectoryRow aria-label="目录导航"><Tooltip title="返回上级目录"><Button aria-label="返回上级目录" icon={<LeftOutlined />} disabled={!parentFolder} onClick={() => parentFolder && loadFolder(parentFolder.id)} /></Tooltip><FolderRow>{crumbs.map((item, index) => <React.Fragment key={item.id}>{index > 0 && <CrumbSeparator aria-hidden="true" />}<li><FolderCrumb type="button" aria-current={item.id === folder ? 'page' : undefined} onClick={() => loadFolder(item.id)}><FolderOutlined />{item.name === '/' ? '根目录' : item.name}</FolderCrumb></li></React.Fragment>)}</FolderRow></DirectoryRow>
    {items.length === 0 && !loading ? <GraphicEmpty title="这个目录还是空的" description="新建目录或上传第一个文件。" /> : <Table className="editorial-ledger" rowKey="id" columns={columns} dataSource={[...folders, ...files]} loading={loading} pagination={false} tableLayout="fixed" onRow={item => ({ ...rowInteraction(item), 'data-cache-entry': item.type === 'file' ? item.id : undefined })} />}
    {page.has_more && <Button icon={<DownOutlined aria-hidden="true" />} loading={loadingMore} disabled={loading} onClick={() => loadFolder(folder, page.next_cursor)}>加载更多</Button>}
    <Modal open={createOpen} title="新建目录" okText="创建" cancelText="取消" confirmLoading={creatingFolder} onOk={handleCreate} onCancel={() => setCreateOpen(false)}><Input autoFocus aria-label="目录名称" value={folderName} onChange={event => setFolderName(event.target.value)} onPressEnter={handleCreate} placeholder="目录名称" /></Modal>
    <Modal open={Boolean(renameTarget)} title="重命名文件" okText="保存" cancelText="取消" confirmLoading={renaming} onOk={handleRename} onCancel={() => setRenameTarget(null)} destroyOnClose><Input autoFocus aria-label="新文件名" value={renameName} onChange={event => setRenameName(event.target.value)} onPressEnter={handleRename} placeholder="新文件名" /></Modal>
    <MoveFileModal open={Boolean(moveTarget)} file={moveTarget} root={root} currentFolderId={folder} onCancel={() => setMoveTarget(null)} onMoved={handleMoved} />
    <AIIndexModal file={aiTarget} open={Boolean(aiTarget)} onClose={() => setAITarget(null)} onStatusChange={handleAIStatusChange} />
    <FileSummaryModal file={summaryTarget} open={Boolean(summaryTarget)} onClose={() => setSummaryTarget(null)} />
    <Modal open={Boolean(imagePreview)} title={imagePreview?.name || '图片预览'} footer={null} width={920} centered destroyOnClose onCancel={() => setImagePreview(null)}><PreviewShell>{imagePreview && <img src={imagePreview.url} alt={imagePreview.name} />}</PreviewShell></Modal>
    <ShareModal open={Boolean(shareTarget)} file={shareTarget} onCancel={() => setShareTarget(null)} />
    <ImportShareModal open={shareOpen} folderId={folder} targetLabel={crumbs.map(item => item.name === '/' ? '根目录' : item.name).join(' / ')} onCancel={() => setShareOpen(false)} onImported={() => loadFolder(folder)} />
  </Workspace></ProductPage>;
};

export default Drive;
