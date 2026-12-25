Feature: The first day with Factory
  Somebody has just started Factory. They want to see an agent finish real work in a project of their own.

  @phone
  Scenario: From the first sign-in to a finished request
    Given a new Factory with a computer that is signed in to Claude Code
    When I sign in
    Then the next step is "AI model"
    When I press "Use Claude Code"
    Then the next step is "Project"
    When I make the project "Weekend"
    And I ask for "Write three ideas for a rainy weekend."
    Then the request belongs to "Weekend"
    And the agent answers "I wrote a note with three ideas."
    When I keep the result
    Then the request is done
    And "Weekend" has the note "Hello"

  Scenario: The computer has no login, so I paste an API key
    Given a new Factory with a computer that is not signed in
    When I sign in
    Then the next step is "AI model"
    When I press "Choose an AI model"
    And I paste an API key and press "Use this model"
    Then the model is in use
    When I open the Board
    Then the next step is "Project"

  Scenario: The login of the computer does not work any more
    Given a new Factory with a computer whose login has expired
    When I sign in
    And I press "Use Claude Code"
    Then I read "Anthropic did not accept the helper's login or key."
    And the next step is "AI model"
