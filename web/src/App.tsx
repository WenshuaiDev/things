import { useState } from 'react'
import './App.css'

type GreetReply = {
  message: string
  count: number
}

function App() {
  const [name, setName] = useState('world')
  const [reply, setReply] = useState<GreetReply | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)

  const greet = async () => {
    setLoading(true)
    setError('')
    setReply(null)
    try {
      const base = import.meta.env.VITE_API_BASE_URL
      const response = await fetch(`${base}/v1/greeter/${encodeURIComponent(name)}`)
      if (!response.ok) {
        throw new Error(`请求失败：HTTP ${response.status}`)
      }
      setReply((await response.json()) as GreetReply)
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setLoading(false)
    }
  }

  return (
    <main className="page">
      <h1>Greeter</h1>
      <div className="form">
        <input value={name} onChange={(event) => setName(event.target.value)} placeholder="输入名字" />
        <button type="button" onClick={greet} disabled={loading || name.trim() === ''}>
          {loading ? '请求中…' : '问候'}
        </button>
      </div>
      {error && <p className="error">{error}</p>}
      {reply && (
        <section className="result">
          <p>{reply.message}</p>
          <p>调用次数：{reply.count}</p>
        </section>
      )}
    </main>
  )
}

export default App
