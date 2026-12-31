import * as React from "react"

// Page is what a component of a view can know about the page around it.
export const Page = React.createContext<{ busy: boolean; problems: Set<string> }>({ busy: false, problems: new Set() })

// useProblem tells the model what is wrong with a component, as long as problem isn't "".
export function useProblem(problem: string) {
  const { problems } = React.useContext(Page)
  React.useEffect(() => {
    if (!problem) return
    problems.add(problem)
    return () => void problems.delete(problem)
  }, [problem, problems])
}
