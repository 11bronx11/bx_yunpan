import React, { useCallback, useEffect, useRef, useState } from 'react';
import { App, Button, Modal, Spin, Tree } from 'antd';
import { DownOutlined, FolderOutlined } from '@ant-design/icons';
import styled from '@emotion/styled';
import { getBreadcrumb, getChildren, moveFile } from '../services/drive';
import { cacheSession } from '../cache/session';
import { subscribeScope } from '../cache/repository';

const Picker = styled.div`display: grid; gap: 14px; padding-top: 4px;`;
const TreeShell = styled.div`
  min-height: 220px;
  max-height: min(46vh, 360px);
  padding: 8px;
  overflow: auto;
  border: 1px solid var(--divider-strong);
  border-radius: var(--radius-control);
  background: var(--surface-soft);

  .ant-tree { background: transparent; }
  .ant-tree-treenode { box-sizing: border-box; width: 100%; min-width: 0; min-height: 44px; align-items: center; padding: 2px 0; }
  .ant-tree-node-content-wrapper { display: flex; flex: 1; min-width: 0; align-items: center; min-height: 40px; overflow: hidden; }
  .ant-tree-title { width: 100%; min-width: 0; }
`;
const Loading = styled.div`display: grid; min-height: 200px; place-items: center;`;
const FolderTitle = styled.span`display: flex; width: 100%; min-width: 0; gap: 8px; align-items: center; justify-content: space-between;`;
const FolderName = styled.span`flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;`;
const Current = styled.span`flex: 0 0 auto; color: var(--text-tertiary); font-size: 12px;`;
const Destination = styled.div`
  min-height: 42px;
  padding: 10px 12px;
  border: 1px solid var(--divider);
  border-radius: var(--radius-control);
  color: var(--muted);
  background: var(--white);
  font-size: 13px;
  line-height: 1.55;
  overflow-wrap: anywhere;
  strong { color: var(--ink); font-weight: 600; }
`;

const folderTitle = (name, current) => (
  <FolderTitle><FolderName title={name}>{name}</FolderName>{current && <Current>当前位置，不可选择</Current>}</FolderTitle>
);

const folderNode = (folder, currentFolderId) => ({
  key: folder.id,
  folderName: folder.name === '/' ? '根目录' : folder.name,
  title: folderTitle(folder.name === '/' ? '根目录' : folder.name, folder.id === currentFolderId),
  icon: <FolderOutlined />,
  disabled: folder.id === currentFolderId,
  isLeaf: false,
});

const replaceChildren = (nodes, key, children, append = false) => nodes.map(node => {
  if (node.key === key) {
    const merged = append ? [...(node.children || []).filter(child => !child.pageCursor), ...children] : children;
    return { ...node, children: merged, isLeaf: merged.length === 0 };
  }
  if (!node.children) return node;
  return { ...node, children: replaceChildren(node.children, key, children, append) };
});

const directoryChildren = (response, currentFolderId, parentId) => {
  const items = response.items || [];
  const children = items.filter(item => item.type === 'folder').map(item => folderNode(item, currentFolderId));
  // Directories sort first; once a file appears, all directories are loaded.
  if (response.page?.has_more && response.page.next_cursor && !items.some(item => item.type === 'file')) {
    children.push({ key: `more:${parentId}`, parentId, pageCursor: response.page.next_cursor, selectable: false, isLeaf: true });
  }
  return children;
};

const MoveFileModal = ({ open, file, root, currentFolderId, onCancel, onMoved }) => {
  const { message } = App.useApp();
  const [treeData, setTreeData] = useState([]);
  const [expandedKeys, setExpandedKeys] = useState([]);
  const [selectedFolderId, setSelectedFolderId] = useState(null);
  const [destination, setDestination] = useState('');
  const [loading, setLoading] = useState(false);
  const [moving, setMoving] = useState(false);
  const [browseError, setBrowseError] = useState('');
  const [loadingKeys, setLoadingKeys] = useState([]);
  const [loadedKeys, setLoadedKeys] = useState([]);
  const browseRequest = useRef(null);
  const selectionRequest = useRef(null);
  const pendingFolders = useRef(new Set());

  const loadRoot = useCallback(async () => {
    if (!root) return;
    browseRequest.current?.abort();
    selectionRequest.current?.abort();
    const controller = new AbortController();
    browseRequest.current = controller;
    const { signal } = controller;
    pendingFolders.current = new Set();
    setLoadingKeys([]);
    setLoadedKeys([]);
    setSelectedFolderId(null);
    setDestination('');
    setLoading(true);
    setBrowseError('');
    try {
      const response = await getChildren(root.id, { limit: 50, signal });
      if (signal.aborted) return;
      const node = folderNode(root, currentFolderId);
      node.children = directoryChildren(response, currentFolderId, root.id);
      node.isLeaf = node.children.length === 0;
      setTreeData([node]);
      setExpandedKeys([root.id]);
    } catch (error) {
      if (!signal.aborted && error.name !== 'AbortError') {
        const text = error.message || '目录加载失败，请重试';
        setBrowseError(text);
        message.error({ key: 'move-directory-error', content: text });
      }
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }, [currentFolderId, message, root]);

  useEffect(() => {
    if (!open) return;
    setSelectedFolderId(null);
    setDestination('');
    setTreeData([]);
    loadRoot();
    return () => {
      browseRequest.current?.abort(); selectionRequest.current?.abort();
      message.destroy('move-directory-error');
    };
  }, [loadRoot, message, open]);

  useEffect(() => {
    if (!open || !cacheSession.userId) return undefined;
    const refresh = () => { if (document.visibilityState !== 'hidden') void loadRoot(); };
    const unsubscribe = subscribeScope('tree', cacheSession.userId, refresh);
    window.addEventListener('focus', refresh); window.addEventListener('online', refresh); document.addEventListener('visibilitychange', refresh);
    return () => { unsubscribe(); window.removeEventListener('focus', refresh); window.removeEventListener('online', refresh); document.removeEventListener('visibilitychange', refresh); };
  }, [open, loadRoot]);

  const loadTreePage = async (folderId, cursor = '') => {
    const signal = browseRequest.current?.signal;
    if (!signal || signal.aborted || pendingFolders.current.has(folderId)) return;
    pendingFolders.current.add(folderId);
    setLoadingKeys(current => [...current, folderId]);
    try {
      const response = await getChildren(folderId, { limit: 50, cursor, signal });
      if (signal.aborted) return;
      setTreeData(current => replaceChildren(current, folderId, directoryChildren(response, currentFolderId, folderId), Boolean(cursor)));
      setBrowseError('');
    } catch (error) {
      if (signal.aborted || error.name === 'AbortError') return;
      if (error.code === 'drive.cursor_stale') {
        await loadRoot();
        return;
      }
      const text = error.message || '子目录加载失败，请重试展开';
      setBrowseError(text);
      message.error({ key: 'move-directory-error', content: text });
      throw error;
    } finally {
      if (!signal.aborted) {
        pendingFolders.current.delete(folderId);
        setLoadingKeys(current => current.filter(key => key !== folderId));
      }
    }
  };

  const loadTreeNode = async node => {
    if (!node.children && !node.isLeaf) await loadTreePage(node.key);
  };

  const selectDestination = async (keys, info) => {
    const folderId = keys[0];
    if (!folderId) return;
    selectionRequest.current?.abort();
    const controller = new AbortController();
    selectionRequest.current = controller;
    setSelectedFolderId(folderId);
    setDestination(info.node.folderName);
    try {
      const response = await getBreadcrumb(folderId, { signal: controller.signal });
      const path = (response.items || []).map(item => item.name === '/' ? '根目录' : item.name).join(' / ');
      if (path && !controller.signal.aborted) setDestination(path);
    } catch {
      // The selected folder name remains usable if the path preview fails.
    }
  };

  const submitMove = async () => {
    if (!file || !selectedFolderId || selectedFolderId === currentFolderId || moving) return;
    setMoving(true);
    try {
      await moveFile(file.id, file.version, selectedFolderId);
      await onMoved(destination);
    } catch (error) {
      message.error(error.message || '文件移动失败，请重试');
    } finally {
      setMoving(false);
    }
  };

  return (
    <Modal
      open={open}
      title={file ? `移动“${file.name}”` : '移动文件'}
      okText="移动"
      cancelText="取消"
      confirmLoading={moving}
      okButtonProps={{ disabled: !selectedFolderId || selectedFolderId === currentFolderId }}
      onOk={submitMove}
      onCancel={onCancel}
      destroyOnClose
      width={560}
    >
      <Picker>
        {browseError && <Button onClick={loadRoot}>重试</Button>}
        <TreeShell>
          {loading
            ? <Loading><Spin /></Loading>
            : <Tree
                aria-label="目标目录"
                blockNode
                showIcon
                treeData={treeData}
                expandedKeys={expandedKeys}
                selectedKeys={selectedFolderId ? [selectedFolderId] : []}
                loadData={loadTreeNode}
                loadedKeys={loadedKeys}
                onLoad={setLoadedKeys}
                titleRender={node => node.pageCursor
                  ? <Button type="text" icon={<DownOutlined aria-hidden="true" />} loading={loadingKeys.includes(node.parentId)} onClick={event => { event.stopPropagation(); loadTreePage(node.parentId, node.pageCursor).catch(() => {}); }}>加载更多</Button>
                  : node.title}
                onExpand={setExpandedKeys}
                onSelect={selectDestination}
              />}
        </TreeShell>
        <Destination aria-live="polite">目标位置：<strong>{destination || '请选择目录'}</strong></Destination>
      </Picker>
    </Modal>
  );
};

export default MoveFileModal;
