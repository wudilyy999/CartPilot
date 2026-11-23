/**
 * 商家后台与运营后台共用的 Ant Design 主题令牌。应用侧以
 * `<ConfigProvider theme={{ algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm, token: consoleToken(dark), components: consoleComponents(dark) }}>` 使用。
 */
export function consoleToken(dark: boolean) {
  return {
    colorPrimary: dark ? '#2997ff' : '#0071e3',
    colorInfo: dark ? '#2997ff' : '#0071e3',
    colorSuccess: dark ? '#32d74b' : '#1d8a4e',
    colorWarning: dark ? '#ff9f0a' : '#b25000',
    colorError: dark ? '#ff453a' : '#d70015',
    colorText: dark ? '#f5f5f7' : '#1d1d1f',
    colorTextSecondary: dark ? '#a1a1a6' : '#6e6e73',
    colorTextTertiary: '#86868b',
    colorBgLayout: dark ? '#000000' : '#f5f5f7',
    colorBgContainer: dark ? '#1d1d1f' : '#ffffff',
    colorBgElevated: 'var(--vc-glass-strong)',
    colorBgMask: 'rgba(0, 0, 0, 0.24)',
    colorBorder: dark ? 'rgba(255,255,255,0.16)' : 'rgba(0,0,0,0.14)',
    colorBorderSecondary: dark ? 'rgba(255,255,255,0.08)' : 'rgba(0,0,0,0.06)',
    fontFamily: 'var(--vc-font)',
    fontSize: 14,
    borderRadius: 10,
    borderRadiusLG: 14,
    borderRadiusSM: 6,
    controlHeight: 34,
    wireframe: false,
    boxShadowSecondary: 'inset 0 1px 0 var(--vc-glass-edge), var(--vc-glass-shadow)',
  }
}

export function consoleComponents(dark: boolean) {
  return {
    Table: { headerBg: 'transparent', headerColor: dark ? '#a1a1a6' : '#6e6e73', headerSplitColor: 'transparent', rowHoverBg: dark ? 'rgba(255,255,255,0.04)' : 'rgba(0,0,0,0.02)', cellPaddingBlock: 14 },
    Button: { primaryShadow: 'none', defaultShadow: 'none', dangerShadow: 'none', fontWeight: 500 },
    Card: { headerFontSize: 15 },
    Tabs: { horizontalItemGutter: 28 },
    Menu: { itemBg: 'transparent', subMenuItemBg: 'transparent', itemBorderRadius: 8, itemHeight: 36, itemSelectedBg: dark ? 'rgba(255,255,255,0.1)' : 'rgba(0,0,0,0.06)', itemSelectedColor: dark ? '#f5f5f7' : '#1d1d1f', groupTitleFontSize: 12 },
    Segmented: { itemSelectedBg: dark ? '#3a3a3c' : '#ffffff' },
  }
}
