import { lazy, Suspense } from 'react'
import { Routes, Route } from 'react-router-dom'
import { Layout } from './components/layout/Layout'
import { RequireAuth } from './components/auth/RequireAuth'
import { PageLoader } from './components/ui/page-loader'
import { NotFound } from './pages/NotFound'

// 路由懒加载：按需加载页面组件，减小首屏 bundle 体积
const Dashboard = lazy(() => import('./pages/Dashboard').then(m => ({ default: m.Dashboard })))
const Plugins = lazy(() => import('./pages/Plugins').then(m => ({ default: m.Plugins })))
const PluginConfig = lazy(() => import('./pages/PluginConfig'))
const ModelConfig = lazy(() => import('./pages/ModelConfig').then(m => ({ default: m.ModelConfig })))
const LocalModels = lazy(() => import('./pages/LocalModels').then(m => ({ default: m.LocalModels })))
const VoiceConfig = lazy(() => import('./pages/VoiceConfig').then(m => ({ default: m.VoiceConfig })))
const BotConfig = lazy(() => import('./pages/BotConfig').then(m => ({ default: m.BotConfig })))
const AdapterConfig = lazy(() => import('./pages/AdapterConfig').then(m => ({ default: m.AdapterConfig })))
const Knowledge = lazy(() => import('./pages/Knowledge').then(m => ({ default: m.Knowledge })))
const Memory = lazy(() => import('./pages/Memory').then(m => ({ default: m.Memory })))
const Logs = lazy(() => import('./pages/Logs').then(m => ({ default: m.Logs })))
const Chat = lazy(() => import('./pages/Chat').then(m => ({ default: m.Chat })))
const Jargon = lazy(() => import('./pages/Jargon').then(m => ({ default: m.Jargon })))
const Background = lazy(() => import('./pages/Background').then(m => ({ default: m.Background })))
const Emoji = lazy(() => import('./pages/Emoji').then(m => ({ default: m.Emoji })))
const TongShadow = lazy(() => import('./pages/TongShadow').then(m => ({ default: m.TongShadow })))
const Psyche = lazy(() => import('./pages/Psyche').then(m => ({ default: m.Psyche })))
const LocalChat = lazy(() => import('./pages/LocalChat').then(m => ({ default: m.LocalChat })))
const BrowserAgent = lazy(() => import('./pages/BrowserAgent').then(m => ({ default: m.BrowserAgent })))
const PersonProfile = lazy(() => import('./pages/PersonProfile').then(m => ({ default: m.PersonProfile })))
const McpServers = lazy(() => import('./pages/McpServers').then(m => ({ default: m.McpServers })))
const Tools = lazy(() => import('./pages/Tools').then(m => ({ default: m.Tools })))
const Extensions = lazy(() => import('./pages/Extensions').then(m => ({ default: m.Extensions })))

function App() {
  return (
    <Suspense fallback={<PageLoader />}>
      <Routes>
        <Route
          path="/"
          element={
            <RequireAuth>
              <Layout />
            </RequireAuth>
          }
        >
          <Route index element={<Dashboard />} />
          <Route path="plugins" element={<Plugins />} />
          <Route path="plugins/:id/config" element={<PluginConfig />} />
          <Route path="model-config" element={<ModelConfig />} />
          <Route path="local-models" element={<LocalModels />} />
          <Route path="voice-config" element={<VoiceConfig />} />
          <Route path="bot-config" element={<BotConfig />} />
          <Route path="adapter-config" element={<AdapterConfig />} />
          <Route path="knowledge" element={<Knowledge />} />
          <Route path="memory" element={<Memory />} />
          <Route path="person-profile" element={<PersonProfile />} />
          <Route path="logs" element={<Logs />} />
          <Route path="chat" element={<Chat />} />
          <Route path="jargon" element={<Jargon />} />
          <Route path="background" element={<Background />} />
          <Route path="emoji" element={<Emoji />} />
          <Route path="tong-shadow" element={<TongShadow />} />
          <Route path="psyche" element={<Psyche />} />
          <Route path="local-chat" element={<LocalChat />} />
          <Route path="browser-agent" element={<BrowserAgent />} />
          <Route path="mcp-servers" element={<McpServers />} />
          <Route path="tools" element={<Tools />} />
          <Route path="extensions" element={<Extensions />} />
          {/* 404 兜底 */}
          <Route path="*" element={<NotFound />} />
        </Route>
      </Routes>
    </Suspense>
  )
}

export default App
