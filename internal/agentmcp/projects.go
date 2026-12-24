package agentmcp

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type nothing struct{}

// projectRow is a project as the API lists it.
type projectRow struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Picture  string   `json:"picture,omitempty"`
	Main     *string  `json:"main"`
	Folders  []string `json:"folders"`
	Revision int64    `json:"revision"`
}

func (f Factory) projects(ctx context.Context) ([]projectRow, error) {
	var list struct {
		Projects []projectRow `json:"projects"`
	}
	return list.Projects, get(ctx, f, "/v1/project-groups", nil, &list)
}

func (f Factory) project(ctx context.Context, id string) (projectRow, error) {
	projects, err := f.projects(ctx)
	if err != nil {
		return projectRow{}, err
	}
	at := slices.IndexFunc(projects, func(project projectRow) bool { return project.ID == id })
	if at < 0 {
		return projectRow{}, refuse("There is no project with the id %q. list_projects gives the ids.", shorten(id, 80))
	}
	return projects[at], nil
}

type projectView struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Picture string   `json:"picture,omitempty"`
	Main    string   `json:"main_folder,omitempty"`
	Folders []string `json:"folders"`
	Link    string   `json:"link"`
}

func (f Factory) projectView(project projectRow) projectView {
	view := projectView{ID: project.ID, Name: project.Name, Picture: project.Picture, Folders: project.Folders, Link: f.link("project", project.ID)}
	if project.Main != nil {
		view.Main = *project.Main
	}
	return view
}

func runListProjects(ctx context.Context, factory Factory, _ nothing) (any, error) {
	folders, err := factory.Folders()
	if err != nil {
		return nil, refuse("Factory cannot read the projects right now. Try again.")
	}
	projects, err := factory.projects(ctx)
	if err != nil && !hasStatus(err, http.StatusServiceUnavailable) {
		return nil, err
	}
	answer := struct {
		Projects []projectView `json:"projects"`
		Alone    []string      `json:"folders_without_project"`
		Agents   []Agent       `json:"agents"`
	}{Projects: []projectView{}, Alone: []string{}, Agents: append([]Agent{}, factory.Agents...)}
	placed := map[string]bool{}
	for _, project := range projects {
		answer.Projects = append(answer.Projects, factory.projectView(project))
		for _, folder := range project.Folders {
			placed[folder] = true
		}
	}
	for _, folder := range folders {
		if !placed[folder] {
			answer.Alone = append(answer.Alone, folder)
		}
	}
	return answer, nil
}

type createProject struct {
	Name    string `json:"name" desc:"The project's name, at most 80 characters."`
	Picture string `json:"picture,omitempty" enum:"house,shop,bread,pot,plant,paw,book,camera,music,brush,tool,laptop,case,chart,rocket,globe,plane" desc:"A small picture for it."`
	Folder  string `json:"main_folder,omitempty" desc:"A folder or notebook without a project that becomes its main folder. Take only one that is about this project. The people who can open it see the project. Without one only the person you act for and the admin see it."`
}

func runCreateProject(ctx context.Context, factory Factory, arguments createProject) (any, error) {
	body := map[string]any{"name": arguments.Name, "picture": arguments.Picture}
	if arguments.Folder != "" {
		body["folder"] = arguments.Folder
	}
	var made projectRow
	if err := send(ctx, factory, http.MethodPost, "/v1/project-groups", body, &made); err != nil {
		return nil, err
	}
	return factory.projectView(made), nil
}

type updateProject struct {
	ID      string  `json:"project_id" desc:"The project's id from list_projects."`
	Name    *string `json:"name,omitempty" desc:"Its new name."`
	Picture *string `json:"picture,omitempty" enum:"house,shop,bread,pot,plant,paw,book,camera,music,brush,tool,laptop,case,chart,rocket,globe,plane," desc:"Its new picture. Empty for none."`
}

func runUpdateProject(ctx context.Context, factory Factory, arguments updateProject) (any, error) {
	if arguments.Name == nil && arguments.Picture == nil {
		return nil, refuse("Say what to change.")
	}
	project, err := factory.project(ctx, arguments.ID)
	if err != nil {
		return nil, err
	}
	id, err := segment("a project id", project.ID)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"name": project.Name, "revision": project.Revision}
	if arguments.Name != nil {
		body["name"] = *arguments.Name
	}
	if arguments.Picture != nil {
		body["picture"] = *arguments.Picture
	}
	var saved projectRow
	if err := send(ctx, factory, http.MethodPut, "/v1/project-groups/"+id, body, &saved); err != nil {
		return nil, err
	}
	return factory.projectView(saved), nil
}

type moveFolder struct {
	Folder  string  `json:"folder" desc:"The folder or notebook to move, by its name from list_projects."`
	Project *string `json:"project_id" desc:"The project it goes to, by its id from list_projects. Empty to take it out of its project."`
}

func runMoveFolder(ctx context.Context, factory Factory, arguments moveFolder) (any, error) {
	folder, err := segment("a folder", arguments.Folder)
	if err != nil {
		return nil, err
	}
	projects, err := factory.projects(ctx)
	if err != nil {
		return nil, err
	}
	var from, target any
	for _, project := range projects {
		if slices.Contains(project.Folders, folder) {
			from = project.ID
		}
	}
	if *arguments.Project != "" {
		target = *arguments.Project
	}
	if err := send(ctx, factory, http.MethodPut, "/v1/project-folders/"+folder, map[string]any{"project": target, "from": from}, nil); err != nil {
		return nil, err
	}
	return map[string]any{"folder": folder, "project_id": target}, nil
}

type person struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (f Factory) people(ctx context.Context) ([]person, error) {
	var list struct {
		People []person `json:"people"`
	}
	return list.People, get(ctx, f, "/v1/people", nil, &list)
}

func runListPeople(ctx context.Context, factory Factory, _ nothing) (any, error) {
	people, err := factory.people(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"people": people, "you_act_for": factory.Person}, nil
}

// personID finds a person by their id, by their name when only one person has it, or as "me".
func (f Factory) personID(ctx context.Context, who string) (string, error) {
	if who == "me" {
		return f.Person, nil
	}
	people, err := f.people(ctx)
	if err != nil {
		return "", err
	}
	named := []string{}
	for _, person := range people {
		if person.ID == who {
			return who, nil
		}
		if strings.EqualFold(person.Name, strings.TrimSpace(who)) {
			named = append(named, person.ID)
		}
	}
	switch len(named) {
	case 1:
		return named[0], nil
	case 0:
		return "", refuse("There is nobody called %q. list_people gives the names and ids.", shorten(who, 80))
	}
	return "", refuse("More than one person is called %q. Use the id from list_people.", shorten(who, 80))
}

type weeklySummary struct {
	Week     string `json:"week_start,omitempty" desc:"A Monday, as YYYY-MM-DD. This week when left out."`
	Timezone string `json:"timezone,omitempty" desc:"The person's time zone, such as Europe/London. UTC when left out."`
}

func runWeeklySummary(ctx context.Context, factory Factory, arguments weeklySummary) (any, error) {
	type item struct {
		ID         string `json:"id"`
		Title      string `json:"title,omitempty"`
		State      string `json:"state"`
		Folder     string `json:"project,omitempty"`
		OwnerName  string `json:"owner_name,omitempty"`
		FinishedAt string `json:"finished_at,omitempty"`
	}
	var week struct {
		Start     string         `json:"week_start"`
		End       string         `json:"week_end"`
		Previous  string         `json:"previous_week_start"`
		Counts    map[string]int `json:"counts"`
		Finished  []item         `json:"finished"`
		Review    []item         `json:"review"`
		Attention []item         `json:"needs_attention"`
		Working   []item         `json:"in_progress"`
		Waiting   []item         `json:"waiting"`
		Stopped   []item         `json:"stopped"`
		Goals     []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			DueDate string `json:"due_date"`
			Overdue bool   `json:"overdue"`
		} `json:"due_goals,omitempty"`
		Reminders []struct {
			Notebook string `json:"notebook"`
			Page     string `json:"page"`
			Text     string `json:"text"`
			Date     string `json:"date"`
			Time     string `json:"time,omitempty"`
			Overdue  bool   `json:"overdue,omitempty"`
		} `json:"reminders,omitempty"`
		Truncated bool `json:"truncated,omitempty"`
	}
	query := url.Values{"tz": {cmp.Or(arguments.Timezone, "UTC")}}
	if arguments.Week != "" {
		query.Set("week_start", arguments.Week)
	}
	return &week, get(ctx, factory, "/v1/digest", query, &week)
}

// goalRow is a goal as the API gives it. Its folder is called project there.
type goalRow struct {
	ID          string  `json:"id"`
	Folder      string  `json:"project"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Closed      bool    `json:"closed"`
	Owner       string  `json:"owner"`
	OwnerName   string  `json:"owner_name"`
	DueDate     *string `json:"due_date"`

	Progress map[string]int `json:"progress"`
}

type goalView struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Folder      string         `json:"folder"`
	Description string         `json:"description,omitempty"`
	Closed      bool           `json:"closed,omitempty"`
	Owner       string         `json:"owner,omitempty"`
	DueDate     string         `json:"due_date,omitempty"`
	Progress    map[string]int `json:"tickets,omitempty"`
	Link        string         `json:"link"`
}

func (f Factory) goalView(goal goalRow) goalView {
	view := goalView{ID: goal.ID, Name: goal.Name, Folder: goal.Folder, Description: goal.Description, Closed: goal.Closed, Owner: cmp.Or(goal.OwnerName, goal.Owner), Progress: goal.Progress, Link: f.link("goal", goal.ID)}
	if goal.DueDate != nil {
		view.DueDate = *goal.DueDate
	}
	return view
}

type listGoals struct {
	Folder string `json:"folder,omitempty" desc:"Only goals of this folder, by its name from list_projects."`
}

func runListGoals(ctx context.Context, factory Factory, arguments listGoals) (any, error) {
	query := url.Values{}
	if arguments.Folder != "" {
		query.Set("project", arguments.Folder)
	}
	var list struct {
		Goals []goalRow `json:"goals"`
	}
	if err := get(ctx, factory, "/v1/goals", query, &list); err != nil {
		return nil, err
	}
	goals := []goalView{}
	for _, goal := range list.Goals {
		view := factory.goalView(goal)
		view.Description = shorten(view.Description, 200)
		goals = append(goals, view)
	}
	return map[string]any{"goals": goals}, nil
}

type getGoal struct {
	ID string `json:"id" desc:"The goal's id from list_goals."`
}

func runGetGoal(ctx context.Context, factory Factory, arguments getGoal) (any, error) {
	id, err := segment("a goal id", arguments.ID)
	if err != nil {
		return nil, err
	}
	type ticket struct {
		ID    string `json:"id"`
		Title string `json:"title,omitempty"`
		State string `json:"state"`
	}
	var detail struct {
		Goal     goalRow        `json:"goal"`
		Progress map[string]int `json:"progress"`
		Tickets  []ticket       `json:"requests"`
	}
	if err := get(ctx, factory, "/v1/goals/"+id, nil, &detail); err != nil {
		return nil, err
	}
	detail.Goal.Progress = detail.Progress
	return struct {
		Goal    goalView `json:"goal"`
		Tickets []ticket `json:"tickets"`
	}{factory.goalView(detail.Goal), append([]ticket{}, detail.Tickets...)}, nil
}

type createGoal struct {
	Folder      string `json:"folder" desc:"The folder it belongs to, by its name from list_projects."`
	Name        string `json:"name" desc:"What should be reached, in a few words."`
	Description string `json:"description,omitempty" desc:"More about it."`
	Owner       string `json:"owner,omitempty" desc:"The person who looks after it: an id or a name from list_people, or me."`
	DueDate     string `json:"due_date,omitempty" desc:"The day it is due, as YYYY-MM-DD."`
}

func runCreateGoal(ctx context.Context, factory Factory, arguments createGoal) (any, error) {
	body := map[string]any{"project": arguments.Folder, "name": arguments.Name, "description": arguments.Description}
	if arguments.Owner != "" {
		owner, err := factory.personID(ctx, arguments.Owner)
		if err != nil {
			return nil, err
		}
		body["owner"] = owner
	}
	if arguments.DueDate != "" {
		body["due_date"] = arguments.DueDate
	}
	return factory.saveGoal(ctx, http.MethodPost, "/v1/goals", body)
}

type updateGoal struct {
	ID          string  `json:"id" desc:"The goal's id from list_goals."`
	Name        *string `json:"name,omitempty" desc:"Its new name."`
	Description *string `json:"description,omitempty" desc:"Its new description."`
	Owner       *string `json:"owner,omitempty" desc:"The person who looks after it: an id or a name from list_people, or me. Empty for nobody."`
	DueDate     *string `json:"due_date,omitempty" desc:"The day it is due, as YYYY-MM-DD. Empty for none."`
	Closed      *bool   `json:"closed,omitempty" desc:"true closes the goal and false opens it again."`
}

func runUpdateGoal(ctx context.Context, factory Factory, arguments updateGoal) (any, error) {
	id, err := segment("a goal id", arguments.ID)
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if arguments.Name != nil {
		body["name"] = *arguments.Name
	}
	if arguments.Description != nil {
		body["description"] = *arguments.Description
	}
	if arguments.Closed != nil {
		body["closed"] = *arguments.Closed
	}
	if arguments.Owner != nil {
		body["owner"] = nil
		if *arguments.Owner != "" {
			if body["owner"], err = factory.personID(ctx, *arguments.Owner); err != nil {
				return nil, err
			}
		}
	}
	if arguments.DueDate != nil {
		body["due_date"] = nil
		if *arguments.DueDate != "" {
			body["due_date"] = *arguments.DueDate
		}
	}
	if len(body) == 0 {
		return nil, refuse("Say what to change.")
	}
	return factory.saveGoal(ctx, http.MethodPut, "/v1/goals/"+id, body)
}

func (f Factory) saveGoal(ctx context.Context, method, path string, body map[string]any) (any, error) {
	var saved struct {
		Goal goalRow `json:"goal"`
	}
	if err := send(ctx, f, method, path, body, &saved); err != nil {
		return nil, err
	}
	return f.goalView(saved.Goal), nil
}
