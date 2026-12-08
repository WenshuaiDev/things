\getenv db POSTGRES_DB
\getenv password THINGS_OWNER_PASSWORD
CREATE ROLE things_owner LOGIN PASSWORD :'password';
ALTER DATABASE :"db" OWNER TO things_owner;
