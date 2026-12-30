Feature: People and agents in one team
  Joining takes one link. A new user sees the shared work at once, and an agent is a user with a name.

  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the project "Garden"

  Scenario: Join with an email and a starting password
    When I add "Nina Park" with the email "nina@example.com"
    And "Nina Park" signs in with the starting password and chooses a new one
    Then "Nina Park" sees the Board

  Scenario: Open an invite link and find the shared project
    When I invite "sam"
    And "sam" opens the link and chooses a password
    Then "sam" sees the Board
    And "sam" can open the project "Garden"

  Scenario: A project closes while the Board cannot refresh
    Given "Sam" is on the team
    And the ticket "Buy paint"
    When "Sam" finds "Buy paint" on everyone's Board
    And "Sam" loses project access while the ticket list is unavailable
    Then "Sam" no longer sees "Buy paint" on the Board

  Scenario: Follow a saved mention beside a note path in a comment
    Given "Sam" is on the team
    And the ticket "Buy paint"
    When I open the ticket "Buy paint"
    And I give it to "Sam"
    And I comment "@Sam please choose a colour for pages/plan.md."
    And I follow the mention of "Sam"
    Then I see "Buy paint" next for "Sam"

  Scenario: Remove a user who leaves
    Given "Sam" is on the team
    When I remove "Sam" from the team
    Then "Sam" cannot sign in any more

  Scenario: Give an agent a name and work with it
    When I name the agent "Writer"
    And I ask for "Write three ideas"
    Then the ticket is with "Writer"
    And the agent answers "I wrote a note with three ideas."

  Scenario: Add an agent from the plus beside Agents
    When I open Users
    And I add the agent "Builder"
    Then the agent "Builder" is ready

  Scenario: Share an agent's job with the team
    Given "Sam" is on the team
    When I open the page of the agent "Claude Code"
    And I give it the responsibility "Tests and reviews" and instructions "Check the small screen first."
    Then "Sam" can read "Tests and reviews" and "Check the small screen first." on the agent

  Scenario: Pause new work and let a waiting ticket go on
    When I pause the compute
    And I ask for "Write three ideas"
    Then the ticket waits because the compute is paused
    When I resume the compute
    Then the agent answers "I wrote a note with three ideas."

  Scenario: Help a user who lost the password and the phone
    Given "Sam" is on the team
    And "Sam" asks for a code from the phone at every sign-in
    When I reset the two-step sign-in of "Sam"
    And I reset the password of "Sam"
    And "Sam" signs in with the starting password and chooses a new one
    Then "Sam" sees the Board

  Scenario: Let the team grow without me
    Given "Sam" is on the team
    When I name the team "Harbour Lab" and let members invite people
    And "Sam" invites "Kim"
    Then "Kim" is invited to "Harbour Lab"
    When "Kim" opens the link and chooses a password
    Then "Kim" sees the Board
    And I see that "Sam" invited "Kim"

  Scenario: Look at what an agent is doing now
    When I ask for "Count the stars"
    And I open the page of the agent "Claude Code"
    Then the agent is working on "Count the stars"
    When I open the ticket "Count the stars" from there
    Then the ticket is with "Claude Code"

  Scenario: Connect an agent of my own
    When I connect my own agent "Writer"
    And my agent writes the ticket "Water the plants" in "Garden"
    Then "Writer" is connected
    And the ticket "Water the plants" on the Board is from "Writer"
    When I disconnect my agent "Writer"
    Then my agent cannot write tickets any more

  Scenario: Let an agent of my own only read one project
    Given the project "Kitchen"
    When I connect my own agent "Reporter", which may only read "Garden"
    Then my agent sees only the project "Garden"
    And my agent cannot write a ticket in "Garden"
