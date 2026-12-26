/** Whoever follows a wrong address gets the page's own words and a way back. */
export default function NotFound() {
  return (
    <main className="lost">
      <h1>No such seat</h1>
      <p>There is nothing at this address. The recorded race and everything around it are on one page.</p>
      <a className="primary" href={`${process.env.NEXT_PUBLIC_BASE_PATH ?? ""}/`}>Go to the race</a>
    </main>
  );
}
