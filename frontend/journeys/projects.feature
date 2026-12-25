Feature: A project is ready the moment it is made
  A project holds notes, requests and everything else. Nobody has to set up a folder or a notebook first.

  Background:
    Given a Factory that is ready for work
    And I am signed in

  Scenario: Write a note in a new project
    When I make the project "Garden"
    And I write the note "Seeds to buy"
    Then "Garden" has the note "Seeds to buy"

  Scenario: Ask an agent from inside a project
    Given the projects "Garden" and "Kitchen"
    When I open the project "Garden"
    And I start a new request
    Then the new request is for "Garden"

  @phone
  Scenario: Come back the next day
    Given the project "Garden"
    When I sign out and come back the next day
    Then I see the Board
    And I can open the project "Garden"
