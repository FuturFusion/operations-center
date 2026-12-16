import { useAuth } from "context/authContext";
const Home = () => {
  const { isAuthenticated } = useAuth();

  return (
    <>
      <h1>Welcome to Operations Center</h1>
      {!isAuthenticated && <div>Log in with the link on the left.</div>}
    </>
  );
};

export default Home;
