-- 出口代理增加是否经全局翻墙代理跳板的开关
ALTER TABLE proxies
    ADD COLUMN IF NOT EXISTS via_chain BOOLEAN NOT NULL DEFAULT TRUE;
