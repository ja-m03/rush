/** Text that may name seats. A line never breaks inside a name such as C-07. */
export const Said = ({ children }: { children: string }) => children.split(/([A-Y]-\d\d\b)/).map((s, i) => (i % 2 ? <span key={i} className="seat">{s}</span> : s));
