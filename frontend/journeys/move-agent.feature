Feature: Change an agent's setup
  Scenario: A moved agent carries on with its open ticket
    Given a computer with the folder "garden" that Factory does not follow yet
    And a computer with two agent setups
    And I am signed in
    When I set up the folder "garden" in the settings
    When I open Users
    And I add the agent "Writer"
    Then the agent "Writer" is ready
    When I open the project "garden"
    And I ask "Writer" to "Write three ideas"
    Then the agent answers "I wrote a note with three ideas."
    When I open the page of the agent "Writer"
    And I switch to the reviewer setup
    Then the agent "Writer" is ready
    Then I see the reviewer tools and skills
    When I open the Board
    And I open the ticket "Write three ideas"
    And I send it back with "Count the ideas"
    Then the agent answers "I found three ideas in the same file."

  Scenario: A moved agent continues from the open pull request
    Given a Factory that is ready for work
    And I am signed in
    When I open a correction after the agent moved from Birch to Alder
    Then I see the agent working on Alder with the original pull request

  Scenario: The original computer retries a correction after losing project access
    Given a Factory that is ready for work
    And I am signed in
    When I open a correction after Birch regained project access
    Then I see the agent working on Birch with the original pull request

  Scenario: A missing checkout does not block a published correction for any agent
    Given a Factory that is ready for work
    And I am signed in
    When I open an unassigned correction after Birch reported no files
    Then I see the agent working on Alder with the original pull request

  Scenario: Wait for local changes with two corrections queued after moving the agent
    Given a Factory that is ready for work
    And I am signed in
    When I open a returned ticket with two corrections waiting for Birch
    Then I see which files stay on Birch before restarting on Alder
    When I cancel the fresh start
    Then the ticket is still waiting for Birch

  Scenario: Start afresh on the same computer after the ticket folder becomes unusable
    Given a Factory that is ready for work
    And I am signed in
    When I open a correction after Birch could not use its ticket folder on a ticket with two projects
    And I confirm a fresh start on Birch
    Then the correction starts on Birch without another confirmation

  Scenario: Check an agent before assigning a ticket
    Given a computer with the folder "garden" that Factory does not follow yet
    And a computer with two agent setups
    And I am signed in
    When I set up the folder "garden" in the settings
    And I open Users
    And I add the agent "Writer"
    Then the agent "Writer" is ready
    When I switch to the reviewer setup
    And I open the project "garden"
    And the ticket "Write three ideas"
    When I open the ticket "Write three ideas"
    And I check the tools of "Writer" in Assignee
    Then I see the reviewer tools and skills
    When I go back to "Writer" without assigning
    Then the ticket says "Todo"
    When I assign from the tools of "Writer"
    Then the agent answers "I wrote a note with three ideas."

  Scenario: The owner removes a tool that two agents share
    Given a computer with the folder "garden" that Factory does not follow yet
    And a computer with two agent setups
    And the owner installs Visual diff
    And I am signed in
    When I open Users
    And I add the agent "Writer"
    Then the agent "Writer" is ready
    When I switch to the reviewer setup
    Then Visual diff is "Available"
    When I open Users
    And I add the agent "Editor"
    Then the agent "Editor" is ready
    When I switch to the reviewer setup
    Then Visual diff is "Available"
    When the owner removes Visual diff
    Then Visual diff is "Missing"
    And the agent "Editor" is ready
    When I open the page of the agent "Writer"
    Then Visual diff is "Missing"
    And the agent "Writer" is ready
