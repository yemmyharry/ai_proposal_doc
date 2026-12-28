import { createRoot } from 'react-dom/client'
import { createBrowserRouter, RouterProvider } from 'react-router-dom'
import '@fontsource-variable/instrument-sans'
import App from './App.jsx'
import './styles.css'

// A data router, because blocking navigation over unsaved text needs one.
const router = createBrowserRouter([{ path: '*', element: <App /> }])
createRoot(document.getElementById('root')).render(<RouterProvider router={router} />)
