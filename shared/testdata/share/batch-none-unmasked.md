## 批量执行：系统升级

时间：2026-11-12 10:32（UTC+8）　4 台 · 2 成功 · 1 失败　生成：ServerMaster

| 服务器 | 系统 | 结果 | 退出码 | 用时 |
|---|---|---|--:|--:|
| tokyo-web-01 | Debian 12 | 成功 | 0 | 12.4 s |
| sh-web-02 | Ubuntu 22.04 | 失败 | 100 | 8.2 s |
| win-hk-01 | Windows Server 2022 | 成功，需要重启 | 0 | 47.3 s |
| ams-lab | Alpine 3.20 | 跳过 | — | — |

### 输出

**tokyo-web-01**

```
4 upgraded, 0 newly installed, 0 to remove.
```

**sh-web-02**

```
Reading package lists...
E: Could not get lock /var/lib/dpkg/lock-frontend.
mirror 198.51.100.77 token=abc123
```

**win-hk-01**

```
Installed 2 updates. Restart required.
```
