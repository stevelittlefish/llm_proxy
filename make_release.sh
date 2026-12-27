#!/bin/bash
#
# Release script for LLM Proxy
# Usage: ./make_release.sh [-y] <version> <message>
#   -y, --yes  Skip the final confirmation. Stops instead of asking if there are
#              uncommitted changes or the branch is not master.
# Example: ./make_release.sh v1.0.0 "Initial release"

set -e

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

ASSUME_YES=false
if [ "$1" = "-y" ] || [ "$1" = "--yes" ]; then
    ASSUME_YES=true
    shift
fi

# Check if version and message are provided
if [ $# -ne 2 ]; then
    echo -e "${RED}Error: Missing required arguments${NC}"
    echo ""
    echo "Usage: $0 [-y] <version> <message>"
    echo ""
    
    # Show latest tag if available
    LATEST_TAG=$(git describe --tags --abbrev=0 2>/dev/null || git tag -l "v*" | sort -V | tail -1)
    if [ -n "$LATEST_TAG" ]; then
        echo "Latest tag: $LATEST_TAG"
        echo ""
    fi
    
    echo "Example:"
    echo "  $0 v1.0.0 \"Initial release\""
    echo "  $0 v1.2.3 \"Bug fixes and improvements\""
    echo ""
    exit 1
fi

VERSION=$1
MESSAGE=$2

# Validate version format (should start with 'v')
if [[ ! $VERSION =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-.*)?$ ]]; then
    echo -e "${RED}Error: Invalid version format${NC}"
    echo ""
    echo "Version must follow the pattern: v<major>.<minor>.<patch>"
    echo "Examples: v1.0.0, v2.3.1, v1.0.0-beta, v2.0.0-rc1"
    echo ""
    
    # Show latest tag if available
    LATEST_TAG=$(git describe --tags --abbrev=0 2>/dev/null || git tag -l "v*" | sort -V | tail -1)
    if [ -n "$LATEST_TAG" ]; then
        echo "Latest tag: $LATEST_TAG"
        echo ""
    fi
    
    exit 1
fi

# Check if git repo is clean
if ! git diff-index --quiet HEAD --; then
    echo -e "${YELLOW}Warning: You have uncommitted changes${NC}"
    if [ "$ASSUME_YES" = true ]; then
        echo "Aborted: run without -y to continue anyway."
        exit 1
    fi
    read -p "Do you want to continue anyway? (y/N): " -r
    if [[ ! $REPLY =~ ^[Yy]$ ]]; then
        echo "Aborted."
        exit 1
    fi
fi

# Check if we're on master branch
CURRENT_BRANCH=$(git branch --show-current)
if [ "$CURRENT_BRANCH" != "master" ]; then
    echo -e "${YELLOW}Warning: You are on branch '$CURRENT_BRANCH', not 'master'${NC}"
    if [ "$ASSUME_YES" = true ]; then
        echo "Aborted: run without -y to continue anyway."
        exit 1
    fi
    read -p "Do you want to continue anyway? (y/N): " -r
    if [[ ! $REPLY =~ ^[Yy]$ ]]; then
        echo "Aborted."
        exit 1
    fi
fi

# Check if tag already exists
if git rev-parse "$VERSION" >/dev/null 2>&1; then
    echo -e "${RED}Error: Tag $VERSION already exists${NC}"
    echo ""
    echo "Existing tags:"
    git tag -l "v*" | tail -5
    echo ""
    exit 1
fi

# Show summary
echo ""
echo -e "${GREEN}=== Release Summary ===${NC}"
echo "Version:  $VERSION"
echo "Message:  $MESSAGE"
echo "Branch:   $CURRENT_BRANCH"
echo ""

# Confirm
if [ "$ASSUME_YES" != true ]; then
    read -p "Create and push this release? (y/N): " -r
    if [[ ! $REPLY =~ ^[Yy]$ ]]; then
        echo "Aborted."
        exit 1
    fi
fi

echo ""
echo -e "${GREEN}Creating release...${NC}"

# Create annotated tag
git tag -a "$VERSION" -m "$MESSAGE"
echo -e "${GREEN}✓${NC} Created tag $VERSION"

# Push tag
git push origin "$VERSION"
echo -e "${GREEN}✓${NC} Pushed tag to origin"

echo ""
echo -e "${GREEN}=== Release Created Successfully! ===${NC}"
echo ""
echo "GitHub Actions will now build binaries for all platforms."
echo "Check the progress at:"
echo "  https://github.com/stevelittlefish/llm_proxy/actions"
echo ""
echo "Once complete, the release will be available at:"
echo "  https://github.com/stevelittlefish/llm_proxy/releases/tag/$VERSION"
echo ""
