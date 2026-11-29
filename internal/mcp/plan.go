package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"coyotedb.com/coyote/internal/brand"
)

// ormHint is what the plan says about one kind of project.
type ormHint struct {
	envVar string
	// multiHost: the driver takes libpq's several-hosts connection string
	// (it keeps working when one computer is down).
	multiHost bool
	wire      string
}

// ormHints are keyed by lower-case ORM, driver or framework names. Each
// says only what holds for that tool; anything else is left to the AI to
// check in the tool's own documentation.
var ormHints = map[string]ormHint{
	"prisma": {envVar: "DATABASE_URL", wire: "Prisma reads the URL from env(\"DATABASE_URL\") in schema.prisma. Its TLS options differ from libpq's: check Prisma's PostgreSQL connection documentation " +
		"for how it takes the CA certificate file and full certificate checking, and keep the server certificate checked."},
	"drizzle":       {envVar: "DATABASE_URL", wire: "Pass process.env.DATABASE_URL to the Postgres driver Drizzle uses (and to drizzle.config). Check that the driver reads sslrootcert from the URL; if not, give it the CA file's contents as its ssl.ca option."},
	"knex":          {envVar: "DATABASE_URL", wire: "Use connection: process.env.DATABASE_URL in knexfile. node-postgres takes one host; check it reads sslrootcert, or set ssl.ca from the CA file."},
	"sequelize":     {envVar: "DATABASE_URL", wire: "Pass process.env.DATABASE_URL to new Sequelize(...). node-postgres takes one host; check it reads sslrootcert, or set dialectOptions.ssl.ca from the CA file."},
	"typeorm":       {envVar: "DATABASE_URL", wire: "Set url: process.env.DATABASE_URL in the DataSource. node-postgres takes one host; check it reads sslrootcert, or set ssl.ca from the CA file."},
	"kysely":        {envVar: "DATABASE_URL", wire: "Give process.env.DATABASE_URL to the pg Pool. node-postgres takes one host; check it reads sslrootcert, or set ssl.ca from the CA file."},
	"pg":            {envVar: "DATABASE_URL", wire: "new pg.Pool({ connectionString: process.env.DATABASE_URL }). It takes one host; check it reads sslrootcert, or set ssl.ca from the CA file."},
	"node-postgres": {envVar: "DATABASE_URL", wire: "new pg.Pool({ connectionString: process.env.DATABASE_URL }). It takes one host; check it reads sslrootcert, or set ssl.ca from the CA file."},
	"django":        {envVar: "DATABASE_URL", wire: "Read DATABASE_URL in settings.py (for example with dj-database-url or django-environ) into DATABASES['default']; keep sslmode and sslrootcert as OPTIONS if the helper drops them."},
	"sqlalchemy":    {envVar: "DATABASE_URL", wire: "SQLAlchemy needs the driver in the scheme: change postgresql:// to postgresql+psycopg:// (psycopg 3) or postgresql+psycopg2://. Alembic: read the same variable in env.py."},
	"alembic":       {envVar: "DATABASE_URL", wire: "In alembic env.py, read DATABASE_URL and set sqlalchemy.url; SQLAlchemy needs postgresql+psycopg:// (psycopg 3) or postgresql+psycopg2:// as the scheme."},
	"psycopg":       {envVar: "DATABASE_URL", multiHost: true, wire: "psycopg.connect(os.environ['DATABASE_URL']); libpq takes the several-hosts form."},
	"rails":         {envVar: "DATABASE_URL", wire: "Rails uses DATABASE_URL when it is set (config/database.yml can also say url: <%= ENV['DATABASE_URL'] %>)."},
	"activerecord":  {envVar: "DATABASE_URL", wire: "Rails uses DATABASE_URL when it is set (config/database.yml can also say url: <%= ENV['DATABASE_URL'] %>)."},
	"pgx":           {envVar: "DATABASE_URL", multiHost: true, wire: "pgxpool.New(ctx, os.Getenv(\"DATABASE_URL\")); pgx takes the several-hosts form."},
	"gorm":          {envVar: "DATABASE_URL", multiHost: true, wire: "gorm.Open(postgres.Open(os.Getenv(\"DATABASE_URL\"))); its driver is pgx, which takes the several-hosts form."},
	"sqlc":          {envVar: "DATABASE_URL", multiHost: true, wire: "Open the pgx pool with os.Getenv(\"DATABASE_URL\"); pgx takes the several-hosts form."},
	"spring": {envVar: "SPRING_DATASOURCE_URL", wire: "Java uses a JDBC URL: jdbc:postgresql://HOST:PORT,HOST:PORT/DATABASE?sslmode=verify-full&sslrootcert=CA_FILE&targetServerType=primary, " +
		"with the user and password in SPRING_DATASOURCE_USERNAME and SPRING_DATASOURCE_PASSWORD. Build it from the parts in the answer."},
}

func hintFor(in planIn) (string, ormHint, bool) {
	for _, k := range []string{in.ORM, in.Framework, in.Language} {
		k = strings.ToLower(strings.TrimSpace(k))
		if h, ok := ormHints[k]; ok {
			return k, h, true
		}
		// "drizzle-orm", "Django 5", "next.js + prisma": first known word.
		for _, w := range strings.FieldsFunc(k, func(r rune) bool { return r == ' ' || r == '+' || r == '/' || r == ',' }) {
			for _, c := range []string{w, strings.TrimSuffix(w, "-orm"), strings.TrimPrefix(w, "@prisma/")} {
				if h, ok := ormHints[c]; ok {
					return c, h, true
				}
			}
		}
	}
	return "", ormHint{envVar: "DATABASE_URL"}, false
}

// ---- plan_project_database ----

type planIn struct {
	ProjectName      string   `json:"project_name" jsonschema:"the project's name (from package.json, pyproject, the folder name); the database is named after it"`
	Language         string   `json:"language,omitempty" jsonschema:"for example TypeScript, Python, Go, Ruby"`
	Framework        string   `json:"framework,omitempty" jsonschema:"for example Next.js, Django, Rails, FastAPI"`
	ORM              string   `json:"orm,omitempty" jsonschema:"the ORM or driver, for example Prisma, Drizzle, SQLAlchemy, pgx"`
	MigrationTool    string   `json:"migration_tool,omitempty" jsonschema:"how the project changes its tables, for example prisma migrate, alembic, rails db:migrate"`
	MigrationsDir    string   `json:"migrations_dir,omitempty" jsonschema:"where existing migrations are, if any"`
	EnvFiles         []string `json:"env_files,omitempty" jsonschema:"env files the project already has, for example .env or .env.local"`
	EnvVar           string   `json:"env_var,omitempty" jsonschema:"the variable the project already reads for the database, if any"`
	GitignoreCovers  *bool    `json:"gitignore_covers_env,omitempty" jsonschema:"whether .gitignore already lists the env file"`
	AppOnThisMachine *bool    `json:"app_runs_on_this_computer,omitempty" jsonschema:"whether the app runs on this computer (default true)"`
	Access           string   `json:"access,omitempty" jsonschema:"owner (default), read_write or read_only for the app's user"`
}

type planStep struct {
	Step int    `json:"step"`
	Who  string `json:"who"` // "coyotedb" or "you (the AI)"
	What string `json:"what"`
}

type planOut struct {
	Summary     string         `json:"summary"`
	Database    string         `json:"database"`
	User        string         `json:"user"`
	Access      string         `json:"access"`
	EnvVar      string         `json:"env_var"`
	EnvFile     string         `json:"env_file"`
	Steps       []planStep     `json:"steps"`
	ApplyArgs   map[string]any `json:"apply_project_plan_arguments"`
	Notes       []string       `json:"notes,omitempty"`
	CanApplyNow bool           `json:"can_apply_now"`
	Next        string         `json:"next"`
}

// dbNameFor turns a project name into a database name.
func dbNameFor(project string) string {
	var b strings.Builder
	under := false
	for _, r := range strings.ToLower(project) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			under = false
		case !under && b.Len() > 0:
			b.WriteByte('_')
			under = true
		}
	}
	s := strings.Trim(b.String(), "_")
	if s == "" {
		s = "project"
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "db_" + s
	}
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "_")
	}
	if checkName("database", s) != nil {
		s += "_db"
	}
	return s
}

func (s *server) planProject(ctx context.Context, in planIn) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.ProjectName) == "" {
		return nil, nil, fail("No project_name given. Next: pass the project's name (from package.json, pyproject.toml or the folder name).")
	}
	o, err := s.makePlan(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	return jsonResult(o)
}

func (s *server) makePlan(ctx context.Context, in planIn) (planOut, error) {
	db := dbNameFor(in.ProjectName)
	user := defaultUser(db)
	access := in.Access
	if access == "" {
		access = AccessOwner
	}
	if access != AccessOwner && access != AccessReadWrite && access != AccessReadOnly {
		return planOut{}, fail("access must be owner, read_write or read_only, not %q. Next: call again with one of them.", access)
	}
	name, hint, known := hintFor(in)
	envVar := hint.envVar
	if in.EnvVar != "" {
		v, err := checkEnvVar(in.EnvVar)
		if err != nil {
			return planOut{}, err
		}
		envVar = v
	}
	envFile := ".env"
	if len(in.EnvFiles) > 0 {
		envFile = in.EnvFiles[0]
		for _, f := range in.EnvFiles { // a local-only file is the better home for a secret
			if strings.HasSuffix(f, ".local") {
				envFile = f
				break
			}
		}
	}
	o := planOut{Database: db, User: user, Access: access, EnvVar: envVar, EnvFile: envFile, CanApplyNow: s.writes}
	o.ApplyArgs = map[string]any{"database": db, "user": user, "access": access, "env_var": envVar}

	// What is there already (read only; a plan works without it).
	dbExists, userExists := false, false
	if conn, err := s.readerConn(ctx, ""); err == nil {
		_ = readOnlyTx(ctx, conn, func(tx pgx.Tx) error {
			_ = tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1), EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $2)", db, user).Scan(&dbExists, &userExists)
			return nil
		})
		closeConn(ctx, conn)
	} else {
		o.Notes = append(o.Notes, "Could not look at the database right now: "+s.plain(err))
	}
	onMain := true
	if st, err := s.b.Status(ctx); err == nil && st.Cluster.PrimaryID != st.Self {
		onMain = false
		main := st.Cluster.PrimaryName
		if main == "" {
			main = "(none right now)"
		}
		o.Notes = append(o.Notes, fmt.Sprintf("This computer is not the main computer (%s is). Creating the project's own user needs the main computer. "+
			"Either run the coding tool there, or apply with create_user: false to use the shared app user instead (it works, but every app on this CoyoteDB shares its password).", main))
	}

	step := 0
	add := func(who, what string) {
		step++
		o.Steps = append(o.Steps, planStep{Step: step, Who: who, What: what})
	}
	const us, me = "coyotedb", "you (the AI)"
	if dbExists {
		add(us, fmt.Sprintf("Use the existing database %s (nothing is deleted or changed in it).", db))
	} else {
		add(us, fmt.Sprintf("Create the database %s.", db))
	}
	if userExists {
		add(us, fmt.Sprintf("User %s exists already: give it a new password (the old one stops working; apply needs reset_password: true).", user))
		o.ApplyArgs["reset_password"] = true
	} else {
		add(us, fmt.Sprintf("Create the user %s for it (%s).", user, map[string]string{AccessOwner: "it owns the database and may change its tables", AccessReadWrite: "it may read and write rows, not change tables", AccessReadOnly: "it may only read"}[access]))
	}
	if !onMain {
		o.ApplyArgs["create_user"] = false
	}
	add(us, fmt.Sprintf("Give back the connection string and the exact line %s=\"…\" for the env file.", envVar))
	if in.GitignoreCovers == nil || !*in.GitignoreCovers {
		add(me, fmt.Sprintf("Before writing any secret, make sure .gitignore lists %s (add the line if it does not).", envFile))
	}
	add(me, fmt.Sprintf("Write the line into %s (create the file if needed). Never commit it, print it in logs, or paste it into code.", envFile))
	if known {
		add(me, "Wire it up ("+name+"): "+hint.wire)
	} else {
		add(me, fmt.Sprintf("Make the project read %s for its database connection, and keep sslmode=verify-full and the CA file (sslrootcert) in the driver's settings.", envVar))
	}
	switch {
	case in.MigrationTool != "":
		add(me, fmt.Sprintf("Run the project's migrations with its own tool (%s), so its migration history stays right.", in.MigrationTool))
	case in.MigrationsDir != "":
		add(me, fmt.Sprintf("Run the existing migrations in %s with the project's own tool.", in.MigrationsDir))
	default:
		add(me, "Create the tables: with the project's migration tool if it has one; otherwise with apply_migration (it runs all in one transaction).")
	}
	add(me, "Check with inspect_schema that the tables are there, then tell the person what was set up and where the connection string is.")
	if !hint.multiHost {
		o.Notes = append(o.Notes, "This driver takes one host: use single_host_connection_string from the answer. That computer forwards to the main computer; if that computer itself is down, the app cannot connect until it is back.")
	} else {
		o.Notes = append(o.Notes, "This driver takes several hosts: use connection_string, so the app keeps connecting when one computer is down.")
	}
	if in.AppOnThisMachine != nil && !*in.AppOnThisMachine {
		o.Notes = append(o.Notes, "The app runs on another computer: copy the CA certificate (ca_file in the answer) there and point sslrootcert at its new path.")
	}
	if s.container != "" {
		o.Notes = append(o.Notes, brand.Product+" runs in a container here: the app runs outside it, so save the answer's ca_certificate as a file in the project (for example coyote-ca.crt) and point sslrootcert at that file (see ca_note in the answer).")
	}
	o.Summary = fmt.Sprintf("Set up database %s with its own user %s, and connect the project through %s in %s.", db, user, envVar, envFile)
	if s.writes {
		o.Next = "Show these steps to the person in plain words and ask for a yes. Then call apply_project_plan with apply_project_plan_arguments."
	} else {
		o.Next = "Show these steps to the person. Changes are off on this computer, so apply_project_plan will refuse: the person must first " + s.turnOnWrites() + "."
	}
	return o, nil
}

// ---- apply_project_plan ----

type applyIn struct {
	Database      string `json:"database" jsonschema:"from the plan"`
	User          string `json:"user,omitempty" jsonschema:"from the plan"`
	Access        string `json:"access,omitempty" jsonschema:"from the plan: owner, read_write or read_only"`
	EnvVar        string `json:"env_var,omitempty" jsonschema:"from the plan (default DATABASE_URL)"`
	CreateUser    *bool  `json:"create_user,omitempty" jsonschema:"default true: make the project its own user. false: use the shared app user"`
	ResetPassword bool   `json:"reset_password,omitempty" jsonschema:"the user exists already and the person agreed it gets a new password"`
}

type applyOut struct {
	Database        string   `json:"database"`
	DatabaseCreated bool     `json:"database_created"`
	User            string   `json:"user"`
	UserCreated     bool     `json:"user_created"`
	Rights          string   `json:"rights,omitempty"`
	LoginChecked    string   `json:"login_checked,omitempty"`
	Conn            connOut  `json:"connection"`
	YourSteps       []string `json:"your_steps"`
	Message         string   `json:"message"`
}

func (s *server) applyProject(ctx context.Context, in applyIn) (*mcp.CallToolResult, any, error) {
	if err := s.needWrites("apply_project_plan"); err != nil {
		return nil, nil, err
	}
	envVar, err := checkEnvVar(in.EnvVar)
	if err != nil {
		return nil, nil, err
	}
	created, err := s.ensureDatabase(ctx, in.Database)
	if err != nil {
		return nil, nil, err
	}
	o := applyOut{Database: in.Database, DatabaseCreated: created}
	if in.CreateUser == nil || *in.CreateUser {
		u, err := s.makeUser(ctx, createUserIn{Database: in.Database, User: in.User, Access: in.Access, ResetPassword: in.ResetPassword, EnvVar: envVar})
		if err != nil {
			var nm *NotMainError
			if errors.As(err, &nm) {
				return nil, nil, fail("%s The database %s is ready. Next: run the coding tool on the main computer, or call apply_project_plan again with create_user: false to use the shared app user.", s.plain(err), in.Database)
			}
			return nil, nil, err
		}
		o.User, o.UserCreated, o.Rights, o.LoginChecked, o.Conn = u.User, u.Created, u.Rights, u.Checked, u.Conn
	} else {
		ci, err := s.b.ConnInfo(ctx)
		if err != nil {
			return nil, nil, err
		}
		if ci.Pending {
			return nil, nil, fail("The database is not ready yet: %s. Next: wait a few seconds and try again.", ci.Note)
		}
		u, err := urlFor(ci.URL, "", "", in.Database)
		if err != nil {
			return nil, nil, err
		}
		o.User = ci.User
		o.Conn = s.connectionOut(u, ci.User, in.Database, envVar, ci)
	}
	o.YourSteps = []string{
		"Make sure .gitignore lists the env file before you write the secret into it.",
		"Write connection.env_line into the env file (for example .env). Use connection.single_host_connection_string instead if the driver takes one host.",
		"Never commit the env file, print the connection string in logs or summaries, or paste it into code.",
		"Wire the ORM or driver to read " + envVar + " (see the plan's steps).",
		"Run the project's migrations with its own tool, or create the tables with apply_migration.",
		"Check the tables with inspect_schema and tell the person what was set up.",
	}
	o.Message = fmt.Sprintf("The database side is done: database %s, user %s. The rest are your steps in the project.", in.Database, o.User)
	return jsonResult(o)
}

// ---- prompts ----

func (s *server) addPrompts(srv *mcp.Server) {
	srv.AddPrompt(&mcp.Prompt{
		Name:  "plan_project_database",
		Title: "Set up this project's database with " + brand.Product,
		Description: "Look at the project, make a plan for its database, show it to the person, and only after a yes set it up. " +
			"The plan says which steps " + brand.Product + " does and which are yours.",
		Arguments: []*mcp.PromptArgument{{Name: "goal", Description: "what the person wants, in their words (optional)"}},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		goal := strings.TrimSpace(req.Params.Arguments["goal"])
		if goal == "" {
			goal = "give this project a database on " + brand.Product
		}
		text := "The person wants to: " + goal + ".\n\n" +
			"1. Look at the project, without changing anything: its name, language, framework, ORM or database driver, migration tool and existing migrations, env files (.env, .env.local, ...) and whether .gitignore lists them.\n" +
			"2. Call the coyotedb tool plan_project_database with what you found.\n" +
			"3. Show the plan's steps to the person in plain words, and ask whether to go ahead. Do not change anything before they say yes.\n" +
			"4. After a yes, call apply_project_plan with the plan's apply_project_plan_arguments.\n" +
			"5. Then do your own steps from its answer: .gitignore first, then the env file, then the ORM settings, then the migrations. Never commit the env file or show the connection string in a summary.\n" +
			"6. Check with inspect_schema, and tell the person what was set up and where the connection string is."
		return &mcp.GetPromptResult{
			Description: "Plan first, then set up the project's database.",
			Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}},
		}, nil
	})
}
